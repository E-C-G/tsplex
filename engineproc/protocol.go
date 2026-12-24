// Package engineproc runs a profile's Tailscale engine in a process of its
// own.
//
// A control server can make its client exit (tailcfg.Debug.Exit), and a crash
// or a deadlock in an engine takes its whole process with it. With one process
// per network, that only reaches the network it came from; the daemon keeps
// the shared TUN, DNS and the other networks, and starts the process again.
//
// The daemon starts the process and speaks HTTP/2 to it over the process's
// standard input and output. Nobody else can reach those pipes, so requests
// carry no credentials, and the process ends when the daemon closes them or
// dies. Log lines go to standard error.
package engineproc

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/maisem/tailmix/profile"
	"golang.org/x/net/dns/dnsmessage"
)

// CommandArg is the argument that makes tsplexd run as an engine process.
const CommandArg = "be-engine"

const (
	streamWindow = 1 << 20   // flow-control window of one stream
	connWindow   = 4<<20 - 1 // the most net/http accepts
	maxFrameSize = 1 << 20
	maxStreams   = 1000

	// packetBatchSize bounds how many packet bytes are sent at once.
	packetBatchSize = 64 << 10
)

// startRequest configures the engine. It travels over the pipe rather than in
// arguments or the environment, which other processes could read, because it
// can hold an auth key.
type startRequest struct {
	ProfileID      string
	Alias          string
	Dir            string
	AuthKey        string
	MagicDNSSuffix string
	Verbose        bool
	LogUpload      bool
	LogUploadURL   string
	AllowInbound   bool
	Operators      []string
	SocketDir      string
	// TUNQueues is the number of outbound packet queues, or zero when the
	// daemon has no TUN and only dials.
	TUNQueues int
	TUNName   string
}

// statusUpdate is a status and its place in the order the engine produced
// them. Replies and the watch stream can cross each other.
type statusUpdate struct {
	Seq    uint64
	Status profile.Status
}

type dnsRequest struct {
	Name string
	Type dnsmessage.Type
}

type routeAllRequest struct{ Enabled bool }

type exitNodeRequest struct{ PeerIP netip.Addr }

type inboundRequest struct{ Allow bool }

type operatorsRequest struct{ Operators []string }

// pipeConn is the daemon's or the engine's end of the process's standard
// input and output.
type pipeConn struct {
	io.Reader
	w       io.Writer
	closeFn func() error
}

func (c *pipeConn) Write(b []byte) (int, error)      { return c.w.Write(b) }
func (c *pipeConn) Close() error                     { return c.closeFn() }
func (c *pipeConn) LocalAddr() net.Addr              { return pipeAddr{} }
func (c *pipeConn) RemoteAddr() net.Addr             { return pipeAddr{} }
func (c *pipeConn) SetDeadline(time.Time) error      { return nil }
func (c *pipeConn) SetReadDeadline(time.Time) error  { return nil }
func (c *pipeConn) SetWriteDeadline(time.Time) error { return nil }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "engine-process" }

// A packet frame is a two-byte length, a one-byte queue number and the packet.
const packetHeaderSize = 3

func appendPacket(b []byte, queue int, pkt []byte) ([]byte, error) {
	if len(pkt) > 0xffff {
		return b, fmt.Errorf("packet of %d bytes is too large", len(pkt))
	}
	b = binary.BigEndian.AppendUint16(b, uint16(len(pkt)))
	b = append(b, byte(queue))
	return append(b, pkt...), nil
}

// readPackets calls handle with each packet read from r until r fails. The
// packet is only valid during the call.
func readPackets(r io.Reader, handle func(queue int, pkt []byte) error) error {
	br := bufio.NewReaderSize(r, 2*packetBatchSize)
	for {
		header, err := br.Peek(packetHeaderSize)
		if err != nil {
			return err
		}
		size, queue := int(binary.BigEndian.Uint16(header)), int(header[2])
		if _, err := br.Discard(packetHeaderSize); err != nil {
			return err
		}
		pkt, err := br.Peek(size)
		if err != nil {
			return err
		}
		if err := handle(queue, pkt); err != nil {
			return err
		}
		if _, err := br.Discard(size); err != nil {
			return err
		}
	}
}

func isDatagram(network string) bool { return strings.HasPrefix(network, "udp") }

// copyToStream copies conn to a stream, calling flush after each write. The
// boundaries of datagrams are kept with a two-byte length.
func copyToStream(stream io.Writer, conn net.Conn, datagram bool, flush func() error) error {
	buf := make([]byte, 2+64<<10)
	for {
		n, err := conn.Read(buf[2:])
		if n > 0 {
			out := buf[2 : 2+n]
			if datagram {
				binary.BigEndian.PutUint16(buf, uint16(n))
				out = buf[:2+n]
			}
			if _, err := stream.Write(out); err != nil {
				return err
			}
			if err := flush(); err != nil {
				return err
			}
		}
		if err != nil {
			return err
		}
	}
}

// copyFromStream is the other end of copyToStream.
func copyFromStream(conn net.Conn, stream io.Reader, datagram bool) error {
	if !datagram {
		_, err := io.Copy(conn, stream)
		return err
	}
	buf := make([]byte, 64<<10)
	for {
		var size [2]byte
		if _, err := io.ReadFull(stream, size[:]); err != nil {
			return err
		}
		n := binary.BigEndian.Uint16(size[:])
		if _, err := io.ReadFull(stream, buf[:n]); err != nil {
			return err
		}
		if _, err := conn.Write(buf[:n]); err != nil {
			return err
		}
	}
}

// exitAfter ends the process if it is still running after d.
func exitAfter(d time.Duration) {
	time.AfterFunc(d, func() { os.Exit(1) })
}

func unencryptedHTTP2() *http.Protocols {
	protocols := new(http.Protocols)
	protocols.SetUnencryptedHTTP2(true)
	return protocols
}

// pipeListener accepts one connection, then reports its end.
type pipeListener struct {
	conns  chan net.Conn
	closed chan struct{}
}

func newPipeListener(conn *pipeConn) *pipeListener {
	l := &pipeListener{conns: make(chan net.Conn, 1), closed: make(chan struct{})}
	closeConn := conn.closeFn
	conn.closeFn = sync.OnceValue(func() error {
		defer close(l.closed)
		return closeConn()
	})
	l.conns <- conn
	return l
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.conns:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error   { return nil }
func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }
