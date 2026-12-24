package relogin

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/maisem/tailmix/tsnet"
	"tailscale.com/net/netns"
	tsintegration "tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

func TestRunKeepsTheNode(t *testing.T) {
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	control := &testcontrol.Server{
		DERPMap: tsintegration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		Logf:    logger.Discard,
	}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)
	node := &tsnet.Server{
		Dir: t.TempDir(), ControlURL: control.HTTPTestServer.URL, Hostname: "node",
		Logf: logger.Discard, UserLogf: logger.Discard,
	}
	t.Cleanup(func() { node.Close() })
	before, err := node.Up(ctx)
	if err != nil {
		t.Fatal(err)
	}
	lc, err := node.LocalClient()
	if err != nil {
		t.Fatal(err)
	}

	control.RequireAuth = true
	pages := 0
	if err := Run(ctx, lc, func(url string) error {
		pages++
		if st, err := lc.StatusWithoutPeers(ctx); err != nil || st.BackendState != "Running" {
			t.Errorf("the network does not run while waiting for the user: %+v, %v", st, err)
		}
		if !control.CompleteAuth(url) {
			t.Errorf("the control server does not know %q", url)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if pages != 1 {
		t.Errorf("showed %d login pages, want 1", pages)
	}
	after, err := node.Up(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if after.TailscaleIPs[0] != before.TailscaleIPs[0] {
		t.Errorf("address changed from %v to %v", before.TailscaleIPs, after.TailscaleIPs)
	}
}
