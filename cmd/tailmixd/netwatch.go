package main

import (
	"fmt"
	"time"

	"tailscale.com/net/netmon"
	"tailscale.com/types/logger"
	"tailscale.com/util/eventbus"
)

const (
	// networkSettleDelay groups the many changes of one resume or Wi-Fi switch.
	networkSettleDelay = 2 * time.Second
	networkRetryMax    = time.Minute
)

// watchHostNetwork calls changed when the computer's network interfaces or
// addresses change, and when it wakes up from sleep.
func watchHostNetwork(changed func()) (stop func(), err error) {
	bus := eventbus.New()
	monitor, err := netmon.New(bus, logger.Discard)
	if err != nil {
		bus.Close()
		return nil, fmt.Errorf("watch the network: %w", err)
	}
	monitor.RegisterChangeCallback(func(*netmon.ChangeDelta) { changed() })
	monitor.Start()
	return func() {
		_ = monitor.Close()
		bus.Close()
	}, nil
}

// networkRefresh says when to apply the routes and DNS settings again after
// the host's network changed, and to retry while the system refuses them.
type networkRefresh struct {
	timer *time.Timer
	delay time.Duration // before the next retry
}

func newNetworkRefresh() *networkRefresh {
	r := &networkRefresh{timer: time.NewTimer(time.Hour)}
	r.timer.Stop()
	return r
}

func (r *networkRefresh) changed() {
	r.delay = networkSettleDelay
	r.timer.Reset(networkSettleDelay)
}

func (r *networkRefresh) failed() {
	r.delay = min(2*r.delay, networkRetryMax)
	r.timer.Reset(r.delay)
}

// refreshNetworkLocked applies the current routes and DNS settings again, even
// though they are unchanged: Windows can lose some of them when the network
// changes or the computer sleeps. Applying them repairs only what differs.
func (s *supervisor) refreshNetworkLocked() error {
	if s.st.Down {
		return nil
	}
	s.planPending.Mapping, s.planPending.DNS = true, true
	return s.reconcileLocked()
}
