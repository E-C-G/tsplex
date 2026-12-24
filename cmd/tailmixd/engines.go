package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sync/atomic"
	"time"

	"github.com/maisem/tailmix/engineproc"
	"github.com/maisem/tailmix/operator"
	tailmixprofile "github.com/maisem/tailmix/profile"
	"tailscale.com/ipn/ipnlocal"
)

const (
	minRestartDelay = time.Second
	maxRestartDelay = time.Minute
	// stableRunTime is how long an engine process must have run for its next
	// failure to count as a first one.
	stableRunTime = 10 * time.Minute
)

// engineProcess is an engine that can stop by itself.
type engineProcess interface {
	tailmixprofile.Engine
	Done() <-chan struct{}
	Err() error
}

// engineRestart tracks the process failures of one profile.
type engineRestart struct {
	failures int
	started  time.Time // when the current process was started
	timer    *time.Timer
}

// restartDelay grows with consecutive failures, so that a network whose
// control server keeps stopping its client stays cheap.
func restartDelay(failures int) time.Duration {
	delay := minRestartDelay
	for range failures - 1 {
		if delay *= 2; delay >= maxRestartDelay {
			return maxRestartDelay
		}
	}
	return delay
}

func (s *supervisor) newTailscaleEngineLocked(cfg tailmixprofile.TSNetConfig) tailmixprofile.Engine {
	if len(s.cfg.EngineCommand) == 0 {
		return tailmixprofile.NewTSNetEngine(cfg)
	}
	return engineproc.New(engineproc.Config{
		Command:   s.cfg.EngineCommand,
		Engine:    cfg,
		SocketDir: s.cfg.SocketDir,
		Operators: s.st.Operators,
		Stderr:    s.cfg.Stderr,
		Logf:      prefixedLogf(s.cfg.Stderr, cfg.ProfileID),
	})
}

// engineExitedLocked handles a process that stopped by itself. The other
// profiles are left alone.
func (s *supervisor) engineExitedLocked(profileID string, engine engineProcess) {
	managed := s.runtimes[profileID]
	if managed == nil || managed.runtime.Engine != tailmixprofile.Engine(engine) {
		return // already stopped or replaced
	}
	managed.exited = true
	if managed.held == nil && managed.status.BackendState == "Running" {
		held := managed.status
		managed.held = &held
	}
	if s.mux != nil {
		s.mux.RemoveProfile(profileID)
	}
	s.scheduleRestartLocked(profileID, engine.Err())
}

func (s *supervisor) scheduleRestartLocked(profileID string, cause error) {
	restart := s.restarts[profileID]
	if restart == nil {
		restart = &engineRestart{}
		s.restarts[profileID] = restart
	}
	if !restart.started.IsZero() && time.Since(restart.started) > stableRunTime {
		restart.failures = 0
	}
	restart.failures++
	delay := restartDelay(restart.failures)
	s.lastErrors[profileID] = cause.Error()
	fmt.Fprintf(s.cfg.Stderr, "profile %s: %v; restarting it in %v\n", s.nameForIDLocked(profileID), cause, delay)
	restart.timer = time.AfterFunc(delay, func() {
		select {
		case s.updates <- runtimeUpdate{profileID: profileID, restart: restart}:
		case <-s.ctx.Done():
		}
	})
}

func (s *supervisor) cancelRestartLocked(profileID string) {
	if restart := s.restarts[profileID]; restart != nil {
		if restart.timer != nil {
			restart.timer.Stop()
		}
		delete(s.restarts, profileID)
	}
}

func (s *supervisor) restartEngineLocked(profileID string, restart *engineRestart) {
	if s.restarts[profileID] != restart {
		return // the profile was stopped or restarted meanwhile
	}
	configured := profileByID(&s.st, profileID)
	if configured == nil || s.st.Down || configured.Disabled || configured.Removed {
		s.cancelRestartLocked(profileID)
		return
	}
	var held *tailmixprofile.Status
	if managed := s.runtimes[profileID]; managed != nil {
		held = managed.held
	}
	_ = s.stopProfileLocked(profileID)
	restart.started = time.Now()
	s.restarts[profileID] = restart
	err := s.startProfileLocked(*configured, "", "")
	if err == nil {
		s.runtimes[profileID].held = held
	} else {
		s.scheduleRestartLocked(profileID, err)
	}
	if err := s.reconcileLocked(); err != nil {
		fmt.Fprintf(s.cfg.Stderr, "profile %s reconcile: %v\n", s.nameForIDLocked(profileID), err)
	}
}

// heldStatus returns what the network plan should see: status, or how the
// network was before its process stopped while a new one is still connecting.
func (m *managedProfile) heldStatus(status tailmixprofile.Status) tailmixprofile.Status {
	if m.held == nil {
		return status
	}
	switch status.BackendState {
	case "", "NoState", "Starting":
		return *m.held
	}
	m.held = nil
	return status
}

// serveEngineLocalAPI serves a profile's LocalAPI from its engine process.
func serveEngineLocalAPI(socketDir, profileID string, backend *ipnlocal.LocalBackend, operators *atomic.Pointer[operator.Set]) (io.Closer, error) {
	group := newProfileAPIGroup(context.Background(), socketDir, operators, os.Stderr)
	go func() {
		for err := range group.Errors() {
			fmt.Fprintf(os.Stderr, "profile LocalAPI error: %v\n", err)
		}
	}()
	return group, group.serve(profileID, backend)
}
