package main

import (
	"context"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/maisem/tailmix/controlapi"
	"github.com/maisem/tailmix/engineproc"
	"github.com/maisem/tailmix/networkplan"
	tailmixprofile "github.com/maisem/tailmix/profile"
	"github.com/maisem/tailmix/state"
	"tailscale.com/net/netns"
	"tailscale.com/tailcfg"
	tsintegration "tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

// TestMain runs the test binary as an engine process when asked to.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == engineproc.CommandArg {
		netns.SetEnabled(false)
		if err := engineproc.Main(serveEngineLocalAPI); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestRestartDelay(t *testing.T) {
	for failures, want := range map[int]time.Duration{
		1: time.Second, 2: 2 * time.Second, 5: 16 * time.Second, 7: time.Minute, 1000: time.Minute,
	} {
		if got := restartDelay(failures); got != want {
			t.Errorf("restartDelay(%d) = %v, want %v", failures, got, want)
		}
	}
}

func TestHeldStatusLastsUntilTheNewEngineConnects(t *testing.T) {
	before := tailmixprofile.Status{ProfileID: "p", BackendState: "Running", PeerCount: 3}
	for next, wantHeld := range map[string]bool{
		"": true, "NoState": true, "Starting": true, "Running": false, "NeedsLogin": false, "Stopped": false,
	} {
		m := &managedProfile{held: &before}
		got := m.heldStatus(tailmixprofile.Status{ProfileID: "p", BackendState: next})
		if held := got.PeerCount == 3; held != wantHeld {
			t.Errorf("state %q: held = %v, want %v", next, held, wantHeld)
		}
		if (m.held != nil) != wantHeld {
			t.Errorf("state %q: kept for later = %v, want %v", next, m.held != nil, wantHeld)
		}
	}
}

// TestControlServerStopsOnlyItsNetwork has one network's control server order
// its client to exit, and checks that the other network does not notice and
// that the first one comes back.
func TestControlServerStopsOnlyItsNetwork(t *testing.T) {
	requirePipePrivileges(t)
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	st := state.State{}
	if err := networkplan.ConfigureSyntheticPools(&st, "", ""); err != nil {
		t.Fatal(err)
	}
	if err := networkplan.EnsureHostIPs(&st); err != nil {
		t.Fatal(err)
	}
	s := newSupervisor(state.NewJSONStore(filepath.Join(dir, "state.json")), st, nil, daemonConfig{
		Mode: "socks", SOCKSAddr: "127.0.0.1:0", SocketDir: dir, Stderr: t.Output(),
		EngineCommand: []string{exe, engineproc.CommandArg},
	})
	runCtx, stop := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- s.Run(runCtx) }()
	t.Cleanup(func() {
		stop()
		if err := <-done; err != nil {
			t.Error(err)
		}
	})
	waitUntil := func(what string, ok func() bool) {
		t.Helper()
		for !ok() {
			select {
			case <-ctx.Done():
				t.Fatalf("timed out waiting for %s", what)
			case err := <-done:
				done <- err
				t.Fatalf("daemon stopped while waiting for %s: %v", what, err)
			case <-time.After(10 * time.Millisecond):
			}
		}
	}
	waitUntil("the daemon", func() bool {
		s.mu.Lock()
		defer s.mu.Unlock()
		return s.control != nil
	})

	controls := map[string]*testcontrol.Server{}
	for _, name := range []string{"home", "work"} {
		control := &testcontrol.Server{
			DERPMap:        tsintegration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
			DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
			MagicDNSDomain: name + ".test",
			Logf:           logger.Discard,
		}
		control.HTTPTestServer = httptest.NewServer(control)
		t.Cleanup(control.HTTPTestServer.Close)
		controls[name] = control
		t.Setenv("TS_CONTROL_URL", control.HTTPTestServer.URL)
		if _, err := s.AddProfile(ctx, controlapi.AddProfileRequest{Name: name}); err != nil {
			t.Fatal(err)
		}
	}
	profile := func(name string) controlapi.Profile {
		t.Helper()
		p, err := s.GetProfile(ctx, name)
		if err != nil {
			t.Fatal(err)
		}
		return p
	}
	engine := func(name string) tailmixprofile.Engine {
		id := profile(name).ID
		s.mu.Lock()
		defer s.mu.Unlock()
		if managed := s.runtimes[id]; managed != nil {
			return managed.runtime.Engine
		}
		return nil
	}
	for name := range controls {
		waitUntil(name+" to connect", func() bool { return profile(name).RuntimeState == "running" })
	}
	homeEngine, workEngine := engine("home"), engine("work")
	homeIPs := profile("home").SelfIPs

	nodes := controls["home"].AllNodes()
	if len(nodes) != 1 {
		t.Fatalf("home has %d nodes, want 1", len(nodes))
	}
	// A restarted engine must find a control server that lets it stay.
	t.Setenv("TS_CONTROL_URL", controls["home"].HTTPTestServer.URL)
	code := 1
	if !controls["home"].AddRawMapResponse(nodes[0].Key, &tailcfg.MapResponse{Debug: &tailcfg.Debug{Exit: &code}}) {
		t.Fatal("home's control server is not connected to its engine")
	}
	waitUntil("home to stop", func() bool { return profile("home").RuntimeState == "error" })
	if p := profile("home"); p.LastError == "" {
		t.Error("the failure is not reported")
	}
	if p := profile("work"); p.RuntimeState != "running" || engine("work") != workEngine {
		t.Errorf("work was disturbed: %+v", p)
	}
	// After a raw response the test server no longer sends its own.
	waitUntil("home's new engine to reach its control server", func() bool {
		response, err := controls["home"].MapResponse(&tailcfg.MapRequest{NodeKey: nodes[0].Key, Version: tailcfg.CurrentCapabilityVersion})
		if err != nil {
			t.Fatal(err)
		}
		return engine("home") != homeEngine && controls["home"].AddRawMapResponse(nodes[0].Key, response)
	})
	waitUntil("home to reconnect", func() bool {
		return engine("home") != homeEngine && profile("home").RuntimeState == "running"
	})
	if got := profile("home").SelfIPs; !slices.EqualFunc(got, homeIPs, func(a, b netip.Addr) bool { return a == b }) {
		t.Errorf("home came back as %v, was %v", got, homeIPs)
	}
	if p := profile("work"); p.RuntimeState != "running" || engine("work") != workEngine {
		t.Errorf("work was disturbed: %+v", p)
	}
	if nodes := controls["home"].AllNodes(); len(nodes) != 1 {
		t.Errorf("home now has %d nodes, want the same one", len(nodes))
	}

	// Its LocalAPI works again from the new process.
	if _, err := os.Stat(profile("home").LocalAPISocket); err != nil {
		t.Errorf("LocalAPI socket: %v", err)
	}
}
