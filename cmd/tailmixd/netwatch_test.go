package main

import (
	"errors"
	"testing"
	"testing/synctest"
	"time"

	tailmixdns "github.com/maisem/tailmix/dns"
	"github.com/maisem/tailmix/packetmap"
	"github.com/maisem/tailmix/tunmux"
)

type refreshDNSService struct {
	tailmixdns.Service
	calls int
}

func (s *refreshDNSService) ConfigureFull(tailmixdns.LiveConfig) error {
	s.calls++
	return nil
}

func TestRefreshNetworkAppliesUnchangedSettings(t *testing.T) {
	s := newLifecycleTestSupervisor(t, lifecycleTestState())
	s.cfg.Mode = "tun"
	device := tunmux.NewChanTUN("refresh-host", 1)
	host := &wireGuardApplyFailHost{device: device}
	dns := &refreshDNSService{}
	s.host, s.dnsService = host, dns
	s.mux = tunmux.NewMux(device, nil, packetmap.New(packetmap.Table{}), nil)
	if err := s.reconcileLocked(); err != nil {
		t.Fatal(err)
	}
	host.calls, dns.calls = 0, 0
	if err := s.reconcileLocked(); err != nil {
		t.Fatal(err)
	}
	if host.calls != 0 || dns.calls != 0 {
		t.Fatalf("an ordinary update applied routes %d times and DNS %d times, want none", host.calls, dns.calls)
	}
	if err := s.refreshNetworkLocked(); err != nil {
		t.Fatal(err)
	}
	if host.calls != 1 || dns.calls != 1 {
		t.Fatalf("applied routes %d times and DNS %d times, want once each", host.calls, dns.calls)
	}

	// What the system refused is applied by the retry.
	host.err = errors.New("adapter not ready")
	if err := s.refreshNetworkLocked(); err == nil {
		t.Fatal("the failure is not reported, so it would not be retried")
	}
	host.err = nil
	if err := s.refreshNetworkLocked(); err != nil {
		t.Fatal(err)
	}
	if host.calls != 3 || dns.calls != 2 {
		t.Errorf("applied routes %d times and DNS %d times, want 3 and 2", host.calls, dns.calls)
	}

	s.st.Down = true
	if err := s.refreshNetworkLocked(); err != nil || host.calls != 3 {
		t.Errorf("touched the system while down: %v", err)
	}
}

func TestNetworkRefreshTiming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := time.Now()
		wait := func(r *networkRefresh) time.Duration {
			before := time.Now()
			<-r.timer.C
			return time.Since(before)
		}
		r := newNetworkRefresh()
		defer r.timer.Stop()
		for range 5 { // changes that follow each other count as one
			r.changed()
			time.Sleep(time.Second)
		}
		wait(r)
		if got := time.Since(start); got != 4*time.Second+networkSettleDelay {
			t.Errorf("applied after %v", got)
		}
		for _, want := range []time.Duration{4, 8, 16, 32, 60, 60} {
			r.failed()
			if got := wait(r); got != want*time.Second {
				t.Errorf("retried after %v, want %v", got, want*time.Second)
			}
		}
		r.changed()
		if got := wait(r); got != networkSettleDelay {
			t.Errorf("a new change waited %v", got)
		}
	})
}
