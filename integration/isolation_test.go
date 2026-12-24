package integration

import (
	"bytes"
	"context"
	"net"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/maisem/tailmix/networkplan"
	"github.com/maisem/tailmix/packetmap"
	"github.com/maisem/tailmix/profile"
	"github.com/maisem/tailmix/secretfile"
	"github.com/maisem/tailmix/state"
	"github.com/maisem/tailmix/tsnet"
	"github.com/maisem/tailmix/tunmux"
	"tailscale.com/ipn"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/net/netns"
	"tailscale.com/net/packet"
	"tailscale.com/tailcfg"
	tsintegration "tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/logger"
)

const (
	echoPort  = 7000 // where each network's peer answers
	localPort = 7001 // where this computer would listen
)

// testNetwork is one network: its own control server, one other device, and
// this computer's engine in it.
type testNetwork struct {
	name   string
	engine *profile.TSNetEngine
	tun    *tunmux.ChanTUN
	status profile.Status
	peer   net.PacketConn
	peerIP netip.Addr
	selfIP netip.Addr
}

// startTestNetwork starts a network whose peer answers every datagram with
// the network's name.
func startTestNetwork(t *testing.T, ctx context.Context, name string) *testNetwork {
	t.Helper()
	control := &testcontrol.Server{
		DERPMap:        tsintegration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: name + ".test",
		Logf:           logger.Discard,
	}
	control.HTTPTestServer = httptest.NewServer(control)
	t.Cleanup(control.HTTPTestServer.Close)

	peer := &tsnet.Server{
		Dir: t.TempDir(), ControlURL: control.HTTPTestServer.URL, Hostname: "peer",
		Store: new(mem.Store), Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard,
	}
	t.Cleanup(func() { peer.Close() })
	st, err := peer.Up(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n := &testNetwork{name: name, peerIP: st.TailscaleIPs[0], tun: tunmux.NewChanTUN(name, 1)}
	n.peer, err = peer.ListenPacket("udp", netip.AddrPortFrom(n.peerIP, echoPort).String())
	if err != nil {
		t.Fatal(err)
	}

	dir := filepath.Join(t.TempDir(), name)
	t.Setenv("TS_CONTROL_URL", control.HTTPTestServer.URL)
	n.engine = profile.NewTSNetEngine(profile.TSNetConfig{
		ProfileID: name, Alias: name, Dir: dir,
		Tun: n.tun, Logf: logger.Discard, UserLogf: logger.Discard,
	})
	if err := n.engine.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.engine.Close() })
	waitFor(t, ctx, name+" to connect", func() bool {
		n.status, err = n.engine.Status(ctx)
		return err == nil && n.status.BackendState == "Running" && len(n.status.SelfIPs) > 0 && len(n.status.Peers) == 1
	})
	n.selfIP = n.status.SelfIPs[0]
	raw, err := os.ReadFile(filepath.Join(dir, "tailscaled.state"))
	if err != nil {
		t.Fatal(err)
	}
	if plaintext := bytes.Contains(raw, []byte(ipn.MachineKeyStateKey)); plaintext == secretfile.Encrypts {
		t.Errorf("node keys in plaintext on disk = %v, want %v", plaintext, !secretfile.Encrypts)
	}
	return n
}

func waitFor(t *testing.T, ctx context.Context, what string, done func() bool) {
	t.Helper()
	for !done() {
		select {
		case <-ctx.Done():
			t.Fatalf("timed out waiting for %s", what)
		case <-time.After(50 * time.Millisecond):
		}
	}
}

// testHost is this computer: its shared adapter and the address peers of each
// network have on it.
type testHost struct {
	tun       *tunmux.ChanTUN
	ip        netip.Addr
	effective map[string]netip.Addr
}

func startTestHost(t *testing.T, ctx context.Context, networks ...*testNetwork) *testHost {
	t.Helper()
	st := state.State{}
	if err := networkplan.ConfigureSyntheticPools(&st, "", ""); err != nil {
		t.Fatal(err)
	}
	tuns := map[string]*tunmux.ChanTUN{}
	var statuses []profile.Status
	for _, n := range networks {
		st.Profiles = append(st.Profiles, state.Profile{ID: n.name, Name: n.name})
		tuns[n.name] = n.tun
		statuses = append(statuses, n.status)
	}
	if err := networkplan.EnsureHostIPs(&st); err != nil {
		t.Fatal(err)
	}
	plan, _, err := new(networkplan.Planner).Update(st, statuses)
	if err != nil {
		t.Fatal(err)
	}
	h := &testHost{tun: tunmux.NewChanTUN("host", 1), ip: plan.State.NATIP, effective: map[string]netip.Addr{}}
	for _, lease := range plan.ActiveLeases {
		for _, n := range networks {
			if lease.NodeKey.ProfileID == n.name && lease.NodeKey.CanonicalIP == n.peerIP {
				h.effective[n.name] = lease.EffectiveIP
			}
		}
	}
	mux := tunmux.NewMux(h.tun, tuns, packetmap.New(plan.Table), logger.Discard)
	muxCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { defer close(done); mux.Run(muxCtx, h.tun) }()
	t.Cleanup(func() { cancel(); h.tun.Close(); <-done })
	return h
}

func udp(src, dst netip.AddrPort, payload string) []byte {
	return packet.Generate(packet.UDP4Header{
		IP4Header: packet.IP4Header{Src: src.Addr(), Dst: dst.Addr()},
		SrcPort:   src.Port(), DstPort: dst.Port(),
	}, []byte(payload))
}

// receive returns the next datagram reaching the host within d.
func (h *testHost) receive(d time.Duration) (from netip.AddrPort, payload string, ok bool) {
	timeout := time.After(d)
	for {
		select {
		case pkt := <-h.tun.Inbound():
			var p packet.Parsed
			p.Decode(pkt.Bytes())
			from, payload = p.Src, string(p.Payload())
			pkt.Release()
			if payload != "" {
				return from, payload, true
			}
		case <-timeout:
			return netip.AddrPort{}, "", false
		}
	}
}

// TestNetworksAreIsolated runs two real networks that gave out the same
// addresses, and checks what each can reach on this computer.
func TestNetworksAreIsolated(t *testing.T) {
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()

	home := startTestNetwork(t, ctx, "home")
	work := startTestNetwork(t, ctx, "work")
	if home.peerIP != work.peerIP {
		t.Fatalf("peers have addresses %v and %v; the test needs a collision", home.peerIP, work.peerIP)
	}
	host := startTestHost(t, ctx, home, work)
	networks := []*testNetwork{home, work}

	// ask sends to n's peer until it answers, and checks who did.
	ask := func(n *testNetwork) {
		t.Helper()
		target := netip.AddrPortFrom(host.effective[n.name], echoPort)
		waitFor(t, ctx, n.name+" to answer", func() bool {
			if err := host.tun.InjectOutbound(0, udp(netip.AddrPortFrom(host.ip, 5000), target, "to-"+n.name)); err != nil {
				t.Fatal(err)
			}
			from, payload, ok := host.receive(500 * time.Millisecond)
			if ok && (from != target || payload != "from-"+n.name) {
				t.Fatalf("asked %s, got %q from %v", n.name, payload, from)
			}
			return ok
		})
		for { // drain answers to retries
			if _, _, ok := host.receive(200 * time.Millisecond); !ok {
				return
			}
		}
	}
	for _, n := range networks {
		go func() {
			buf := make([]byte, 1500)
			for {
				size, from, err := n.peer.ReadFrom(buf)
				if err != nil {
					return
				}
				if got := string(buf[:size]); got != "to-"+n.name {
					t.Errorf("%s received %q", n.name, got)
				}
				n.peer.WriteTo([]byte("from-"+n.name), from)
			}
		}()
	}
	// knock has n's peer open a flow to this computer. It reports whether it
	// arrived.
	knock := func(n *testNetwork) bool {
		t.Helper()
		target := net.UDPAddrFromAddrPort(netip.AddrPortFrom(n.selfIP, localPort))
		for range 5 {
			if _, err := n.peer.WriteTo([]byte("knock-"+n.name), target); err != nil {
				t.Fatal(err)
			}
			from, payload, ok := host.receive(200 * time.Millisecond)
			if !ok {
				continue
			}
			if payload != "knock-"+n.name || from.Addr() != host.effective[n.name] {
				t.Fatalf("%s knocked, host got %q from %v", n.name, payload, from)
			}
			for ok {
				_, _, ok = host.receive(200 * time.Millisecond)
			}
			return true
		}
		return false
	}
	check := func(when string, homeOpen, workOpen bool) {
		t.Helper()
		for _, n := range networks {
			ask(n)
		}
		if got := knock(home); got != homeOpen {
			t.Errorf("%s: home reaches this computer = %v, want %v", when, got, homeOpen)
		}
		if got := knock(work); got != workOpen {
			t.Errorf("%s: work reaches this computer = %v, want %v", when, got, workOpen)
		}
	}

	check("by default", false, false)

	home.engine.SetAllowInbound(true)
	check("after opening home", true, false)

	// The preference behind "ts set --shields-up=false" cannot open a network.
	backend, err := work.engine.LocalBackend()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := backend.EditPrefs(&ipn.MaskedPrefs{ShieldsUpSet: true}); err != nil {
		t.Fatal(err)
	}
	check("after clearing work's shields-up preference", true, false)

	home.engine.SetAllowInbound(false)
	check("after closing home", false, false)
}
