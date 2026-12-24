package engineproc_test

import (
	"context"
	"io"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/maisem/tailmix/engineproc"
	"github.com/maisem/tailmix/operator"
	"github.com/maisem/tailmix/profile"
	"github.com/maisem/tailmix/tsnet"
	"github.com/maisem/tailmix/tunmux"
	"golang.org/x/net/dns/dnsmessage"
	"tailscale.com/ipn/ipnlocal"
	"tailscale.com/ipn/store/mem"
	"tailscale.com/net/netns"
	"tailscale.com/net/packet"
	"tailscale.com/tailcfg"
	tsintegration "tailscale.com/tstest/integration"
	"tailscale.com/tstest/integration/testcontrol"
	"tailscale.com/types/key"
	"tailscale.com/types/logger"
)

// TestMain runs the test binary as an engine process when asked to.
func TestMain(m *testing.M) {
	if len(os.Args) == 2 && os.Args[1] == engineproc.CommandArg {
		netns.SetEnabled(false)
		if err := engineproc.Main(noLocalAPI); err != nil {
			os.Exit(1)
		}
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func noLocalAPI(string, string, *ipnlocal.LocalBackend, *atomic.Pointer[operator.Set]) (io.Closer, error) {
	return io.NopCloser(nil), nil
}

const peerPort = 7000

type network struct {
	control *testcontrol.Server
	engine  *engineproc.Engine
	tun     *tunmux.ChanTUN
	selfIP  netip.Addr
	peerIP  netip.Addr
	peer    *tsnet.Server
}

// startNetwork starts a network with one other device, which echoes UDP and
// TCP on peerPort, and this computer's engine in its own process.
func startNetwork(t testing.TB, ctx context.Context) *network {
	t.Helper()
	netns.SetEnabled(false)
	t.Cleanup(func() { netns.SetEnabled(true) })
	n := &network{control: &testcontrol.Server{
		DERPMap:        tsintegration.RunDERPAndSTUN(t, logger.Discard, "127.0.0.1"),
		DNSConfig:      &tailcfg.DNSConfig{Proxied: true},
		MagicDNSDomain: "net.test",
		Logf:           logger.Discard,
	}}
	n.control.HTTPTestServer = httptest.NewServer(n.control)
	t.Cleanup(n.control.HTTPTestServer.Close)
	n.peer = &tsnet.Server{
		Dir: t.TempDir(), ControlURL: n.control.HTTPTestServer.URL, Hostname: "peer",
		Store: new(mem.Store), Ephemeral: true, Logf: logger.Discard, UserLogf: logger.Discard,
	}
	t.Cleanup(func() { n.peer.Close() })
	st, err := n.peer.Up(ctx)
	if err != nil {
		t.Fatal(err)
	}
	n.peerIP = st.TailscaleIPs[0]
	addr := netip.AddrPortFrom(n.peerIP, peerPort).String()
	udp, err := n.peer.ListenPacket("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 1500)
		for {
			size, from, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			udp.WriteTo(buf[:size], from)
		}
	}()
	tcp, err := n.peer.Listen("tcp", addr)
	if err != nil {
		t.Fatal(err)
	}
	go func() {
		for {
			conn, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() { defer conn.Close(); io.Copy(conn, conn) }()
		}
	}()

	t.Setenv("TS_CONTROL_URL", n.control.HTTPTestServer.URL)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	n.tun = tunmux.NewChanTUN("test", 2)
	n.engine = engineproc.New(engineproc.Config{
		Command: []string{exe, engineproc.CommandArg},
		Engine:  profile.TSNetConfig{ProfileID: "p", Alias: "p", Dir: filepath.Join(t.TempDir(), "p"), Tun: n.tun},
		Stderr:  io.Discard,
		Logf:    t.Logf,
	})
	if err := n.engine.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { n.engine.Close() })
	updates := make(chan struct{}, 1)
	go n.engine.WatchUpdates(ctx, func() {
		select {
		case updates <- struct{}{}:
		default:
		}
	})
	for {
		status, err := n.engine.Status(ctx)
		if err != nil {
			t.Fatal(err)
		}
		if status.BackendState == "Running" && len(status.SelfIPs) > 0 && len(status.Peers) == 1 {
			n.selfIP = status.SelfIPs[0]
			return n
		}
		select {
		case <-updates:
		case <-ctx.Done():
			t.Fatalf("network did not start: %+v", status)
		}
	}
}

func (n *network) udpToPeer(payload string) []byte {
	return packet.Generate(packet.UDP4Header{
		IP4Header: packet.IP4Header{Src: n.selfIP, Dst: n.peerIP},
		SrcPort:   5000, DstPort: peerPort,
	}, []byte(payload))
}

// receive returns the payload of the next UDP packet the engine delivers.
func (n *network) receive(d time.Duration) string {
	timeout := time.After(d)
	for {
		select {
		case pkt := <-n.tun.Inbound():
			var p packet.Parsed
			p.Decode(pkt.Bytes())
			payload := string(p.Payload())
			pkt.Release()
			if payload != "" {
				return payload
			}
		case <-timeout:
			return ""
		}
	}
}

func TestEngineProcess(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	n := startNetwork(t, ctx)

	t.Run("packets", func(t *testing.T) {
		for queue := range 2 {
			var got string
			for got == "" && ctx.Err() == nil {
				if err := n.tun.InjectOutbound(queue, n.udpToPeer("ping")); err != nil {
					t.Fatal(err)
				}
				got = n.receive(500 * time.Millisecond)
			}
			if got != "ping" {
				t.Fatalf("queue %d: got %q", queue, got)
			}
		}
	})
	t.Run("dial", func(t *testing.T) {
		for _, network := range []string{"tcp", "udp"} {
			dialCtx, cancelDial := context.WithCancel(ctx)
			conn, err := n.engine.Dial(dialCtx, network, netip.AddrPortFrom(n.peerIP, peerPort).String())
			// The connection must survive the end of the dial's context.
			cancelDial()
			if err != nil {
				t.Fatal(network, err)
			}
			conn.SetDeadline(time.Now().Add(10 * time.Second))
			for _, message := range []string{"first", "second message"} {
				if _, err := conn.Write([]byte(message)); err != nil {
					t.Fatal(network, err)
				}
				buf := make([]byte, 100)
				size, err := conn.Read(buf)
				if err != nil || string(buf[:size]) != message {
					t.Fatalf("%s: got %q, %v", network, buf[:size], err)
				}
			}
			conn.Close()
		}
		dialCtx, cancelDial := context.WithTimeout(ctx, 200*time.Millisecond)
		defer cancelDial()
		if conn, err := n.engine.Dial(dialCtx, "tcp", "100.99.99.99:1"); err == nil {
			conn.Close()
			t.Fatal("dialed a device that does not exist")
		}
	})
	t.Run("dns", func(t *testing.T) {
		response, err := n.engine.QueryDNSContext(ctx, "peer.net.test.", dnsmessage.TypeA)
		if err != nil {
			t.Fatal(err)
		}
		var msg dnsmessage.Message
		if err := msg.Unpack(response); err != nil {
			t.Fatal(err)
		}
		if len(msg.Questions) != 1 {
			t.Fatalf("got %+v", msg)
		}
	})
	t.Run("preferences", func(t *testing.T) {
		status := func() profile.Status {
			st, err := n.engine.Status(ctx)
			if err != nil {
				t.Fatal(err)
			}
			return st
		}
		if !status().ShieldsUp {
			t.Error("incoming connections are open by default")
		}
		n.engine.SetAllowInbound(true)
		if status().ShieldsUp {
			t.Error("incoming connections stayed closed")
		}
		n.engine.SetAllowInbound(false)
		if !status().ShieldsUp {
			t.Error("incoming connections stayed open")
		}
		if err := n.engine.SetRouteAll(ctx, true); err != nil || !status().RouteAll {
			t.Errorf("accept routes: %v, %v", status().RouteAll, err)
		}
	})
	t.Run("close", func(t *testing.T) {
		start := time.Now()
		n.engine.Close()
		if d := time.Since(start); d > 5*time.Second {
			t.Errorf("closing took %v", d)
		}
		if _, err := n.engine.Status(ctx); err == nil {
			t.Error("a closed engine still has a status")
		}
		if err := n.tun.InjectOutbound(0, n.udpToPeer("late")); err == nil {
			t.Error("the TUN of a closed engine is still open")
		}
	})
}

// TestControlServerStopsOnlyItsEngine sends the message with which a control
// server makes its client exit.
func TestControlServerStopsOnlyItsEngine(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	n := startNetwork(t, ctx)
	var self key.NodePublic
	for _, node := range n.control.AllNodes() {
		if len(node.Addresses) > 0 && node.Addresses[0].Addr() == n.selfIP {
			self = node.Key
		}
	}
	code := 3
	if !n.control.AddRawMapResponse(self, &tailcfg.MapResponse{Debug: &tailcfg.Debug{Exit: &code}}) {
		t.Fatal("control server is not connected to the engine")
	}
	select {
	case <-n.engine.Done():
	case <-ctx.Done():
		t.Fatal("the engine process did not exit")
	}
	if err := n.engine.Err(); err == nil {
		t.Fatal("no exit error")
	}
	if conn, err := n.engine.Dial(ctx, "tcp", "100.64.0.1:1"); err == nil {
		conn.Close()
		t.Fatal("dialed through an engine that exited")
	}
}
