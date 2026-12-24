package engineproc

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os/exec"
	"strings"
	"sync"
	"time"

	"github.com/maisem/tailmix/profile"
	"github.com/tailscale/wireguard-go/conn"
	"github.com/tailscale/wireguard-go/tun"
	"golang.org/x/net/dns/dnsmessage"
	"tailscale.com/types/logger"
)

const (
	startTimeout   = 20 * time.Second
	requestTimeout = 5 * time.Second
	closeTimeout   = 6 * time.Second

	healthInterval = 30 * time.Second
	healthTimeout  = 20 * time.Second
	// maxHealthMisses tolerates a check cut short by the computer sleeping.
	maxHealthMisses = 3
)

// Config describes an engine process.
type Config struct {
	// Command is the program and arguments that run [Main].
	Command []string
	// Engine configures the engine. Tun must be nil or a
	// [tun.MultiQueueDevice]. Logf only selects verbose logs.
	Engine    profile.TSNetConfig
	SocketDir string
	Operators []string
	// Stderr receives the process's log lines.
	Stderr io.Writer
	Logf   logger.Logf
}

// Engine is a [profile.Engine] in a process of its own. It is used once: after
// the process exits, every method fails and [Engine.Done] is closed.
type Engine struct {
	cfg    Config
	cmd    *exec.Cmd
	stdin  io.Closer
	client *http.ClientConn
	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	mu      sync.Mutex
	last    statusUpdate
	exitErr error
}

var (
	_ profile.Engine                       = (*Engine)(nil)
	_ profile.RoutePreferenceController    = (*Engine)(nil)
	_ profile.ExitNodePreferenceController = (*Engine)(nil)
)

// New returns an engine whose process is not started yet.
func New(cfg Config) *Engine {
	if cfg.Logf == nil {
		cfg.Logf = logger.Discard
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Engine{cfg: cfg, ctx: ctx, cancel: cancel, done: make(chan struct{})}
}

// Start starts the process and its engine.
func (e *Engine) Start(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(e.cfg.Command) == 0 {
		return errors.New("engine process has no command")
	}
	device, _ := e.cfg.Engine.Tun.(tun.MultiQueueDevice)
	if e.cfg.Engine.Tun != nil && device == nil {
		return fmt.Errorf("engine process cannot use a %T", e.cfg.Engine.Tun)
	}
	cmd := exec.Command(e.cfg.Command[0], e.cfg.Command[1:]...)
	cmd.Stderr = e.cfg.Stderr
	cmd.SysProcAttr = sysProcAttr()
	cmd.WaitDelay = time.Second
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start network process: %w", err)
	}
	e.cmd, e.stdin = cmd, stdin
	go e.wait()

	transport := &http.Transport{
		Protocols:          unencryptedHTTP2(),
		DisableCompression: true,
		HTTP2: &http.HTTP2Config{
			StrictMaxConcurrentRequests: true,
			MaxReadFrameSize:            maxFrameSize,
		},
		DialContext: func(context.Context, string, string) (net.Conn, error) {
			return &pipeConn{Reader: stdout, w: stdin, closeFn: stdin.Close}, nil
		},
	}
	e.client, err = transport.NewClientConn(ctx, "http", "engine:80")
	if err != nil {
		e.kill("no connection: %v", err)
		return err
	}
	cfg := e.cfg.Engine
	req := startRequest{
		ProfileID:      cfg.ProfileID,
		Alias:          cfg.Alias,
		Dir:            cfg.Dir,
		AuthKey:        cfg.AuthKey,
		MagicDNSSuffix: cfg.MagicDNSSuffix,
		Verbose:        cfg.Logf != nil,
		LogUpload:      cfg.LogUpload,
		LogUploadURL:   cfg.LogUploadURL,
		AllowInbound:   cfg.AllowInbound,
		Operators:      e.cfg.Operators,
		SocketDir:      e.cfg.SocketDir,
	}
	// Auth keys are one-shot credentials; do not retain them.
	e.cfg.Engine.AuthKey = ""
	if device != nil {
		req.TUNQueues = len(device.Queues())
		if req.TUNName, err = device.Name(); err != nil {
			return err
		}
	}
	if err := e.command(ctx, "/start", startTimeout, req); err != nil {
		return err
	}
	if device != nil {
		if err := e.startPackets(device); err != nil {
			return err
		}
	}
	go e.checkHealth()
	return nil
}

func (e *Engine) wait() {
	err := e.cmd.Wait()
	if err == nil {
		err = errors.New("exit status 0")
	}
	e.mu.Lock()
	e.exitErr = fmt.Errorf("network process stopped: %w", err)
	e.mu.Unlock()
	e.cancel()
	if e.cfg.Engine.Tun != nil {
		// The in-process engine closes its TUN too.
		_ = e.cfg.Engine.Tun.Close()
	}
	close(e.done)
}

// Done is closed when the process has exited.
func (e *Engine) Done() <-chan struct{} { return e.done }

// Err reports why the process exited. It is nil while the process runs.
func (e *Engine) Err() error {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.exitErr
}

func (e *Engine) kill(format string, args ...any) {
	e.cfg.Logf("stopping network process: "+format, args...)
	_ = e.cmd.Process.Kill()
}

// Close asks the process to leave its network cleanly, and kills it if it
// does not.
func (e *Engine) Close() error {
	if e.cmd == nil {
		return nil
	}
	_ = e.stdin.Close()
	select {
	case <-e.done:
	case <-time.After(closeTimeout):
		e.kill("it did not stop by itself")
		<-e.done
	}
	return nil
}

// checkHealth kills a process whose engine no longer answers.
func (e *Engine) checkHealth() {
	ticker := time.NewTicker(healthInterval)
	defer ticker.Stop()
	misses := 0
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
		}
		ctx, cancel := context.WithTimeout(e.ctx, healthTimeout)
		res, err := e.do(ctx, http.MethodGet, "/health", nil)
		if err == nil {
			res.Body.Close()
		}
		cancel()
		if err == nil {
			misses = 0
			continue
		}
		if misses++; misses == maxHealthMisses {
			e.kill("it stopped answering: %v", err)
			return
		}
	}
}

// do sends a request. The caller closes the response body.
func (e *Engine) do(ctx context.Context, method, path string, body io.Reader) (*http.Response, error) {
	if e.client == nil {
		return nil, errors.New("network process is not started")
	}
	if err := e.Err(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://engine"+path, body)
	if err != nil {
		return nil, err
	}
	res, err := e.client.RoundTrip(req)
	if err != nil {
		return nil, fmt.Errorf("network process: %w", err)
	}
	if res.StatusCode != http.StatusOK {
		defer res.Body.Close()
		msg, _ := io.ReadAll(io.LimitReader(res.Body, 4<<10))
		return nil, errors.New(strings.TrimSpace(string(msg)))
	}
	return res, nil
}

// command sends a request that answers with the resulting status.
func (e *Engine) command(ctx context.Context, path string, timeout time.Duration, request any) error {
	body, err := json.Marshal(request)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	res, err := e.do(ctx, http.MethodPost, path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var update statusUpdate
	if err := json.NewDecoder(res.Body).Decode(&update); err != nil {
		return err
	}
	e.observe(update)
	return nil
}

func (e *Engine) observe(update statusUpdate) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if update.Seq > e.last.Seq {
		e.last = update
	}
}

// Status returns the last status the process reported. It never waits for the
// process, so one stuck network cannot hold up the others.
func (e *Engine) Status(ctx context.Context) (profile.Status, error) {
	if err := ctx.Err(); err != nil {
		return profile.Status{}, err
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.exitErr != nil {
		return profile.Status{}, e.exitErr
	}
	return e.last.Status, nil
}

// WatchUpdates calls notify after each status change.
func (e *Engine) WatchUpdates(ctx context.Context, notify func()) error {
	res, err := e.do(ctx, http.MethodGet, "/watch", nil)
	if err == nil {
		defer res.Body.Close()
		dec := json.NewDecoder(res.Body)
		for {
			var update statusUpdate
			if err = dec.Decode(&update); err != nil {
				break
			}
			e.observe(update)
			notify()
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func (e *Engine) SetRouteAll(ctx context.Context, enabled bool) error {
	return e.command(ctx, "/route-all", requestTimeout, routeAllRequest{Enabled: enabled})
}

func (e *Engine) SetExitNodeIP(ctx context.Context, peerIP netip.Addr) error {
	return e.command(ctx, "/exit-node", requestTimeout, exitNodeRequest{PeerIP: peerIP})
}

// SetAllowInbound changes whether peers can connect to this computer. If the
// process does not confirm, it is killed: the one that replaces it starts with
// the new setting, so a network is never left open.
func (e *Engine) SetAllowInbound(allow bool) {
	if err := e.command(e.ctx, "/inbound", requestTimeout, inboundRequest{Allow: allow}); err != nil && e.Err() == nil {
		e.kill("cannot change incoming connections: %v", err)
	}
}

// SetOperators changes who can use the profile's LocalAPI. Like
// SetAllowInbound, it never leaves the previous setting in place.
func (e *Engine) SetOperators(operators []string) {
	if err := e.command(e.ctx, "/operators", requestTimeout, operatorsRequest{Operators: operators}); err != nil && e.Err() == nil {
		e.kill("cannot change operators: %v", err)
	}
}

// QueryDNS resolves a query through the network's effective DNS configuration.
func (e *Engine) QueryDNS(name string, queryType dnsmessage.Type) ([]byte, error) {
	return e.QueryDNSContext(e.ctx, name, queryType)
}

// QueryDNSContext is QueryDNS bounded by ctx.
func (e *Engine) QueryDNSContext(ctx context.Context, name string, queryType dnsmessage.Type) ([]byte, error) {
	body, err := json.Marshal(dnsRequest{Name: name, Type: queryType})
	if err != nil {
		return nil, err
	}
	res, err := e.do(ctx, http.MethodPost, "/dns", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	return io.ReadAll(io.LimitReader(res.Body, 64<<10))
}

// Dial connects to addr through the network.
func (e *Engine) Dial(ctx context.Context, network, addr string) (net.Conn, error) {
	// ctx bounds the dial alone, not the connection.
	streamCtx, cancel := context.WithCancel(e.ctx)
	stop := context.AfterFunc(ctx, cancel)
	bodyReader, bodyWriter := io.Pipe()
	query := url.Values{"network": {network}, "addr": {addr}}
	res, err := e.do(streamCtx, http.MethodPost, "/dial?"+query.Encode(), bodyReader)
	if !stop() && err == nil {
		res.Body.Close()
		err = ctx.Err()
	}
	if err != nil {
		cancel()
		bodyReader.Close()
		return nil, err
	}
	local, remote := net.Pipe()
	closeAll := func() {
		remote.Close()
		bodyWriter.Close()
		cancel()
	}
	go func() {
		defer closeAll()
		copyToStream(bodyWriter, remote, isDatagram(network), func() error { return nil })
	}()
	go func() {
		defer closeAll()
		defer res.Body.Close()
		copyFromStream(remote, res.Body, isDatagram(network))
	}()
	return local, nil
}

// startPackets carries packets between device and the process.
func (e *Engine) startPackets(device tun.MultiQueueDevice) error {
	bodyReader, bodyWriter := io.Pipe()
	res, err := e.do(e.ctx, http.MethodPost, "/packets", bodyReader)
	if err != nil {
		return err
	}
	for i, queue := range device.Queues() {
		go func() {
			err := sendPackets(bodyWriter, i, queue)
			bodyWriter.CloseWithError(err)
		}()
	}
	go func() {
		defer res.Body.Close()
		bufs := make([][]byte, 1)
		err := readPackets(res.Body, func(_ int, pkt []byte) error {
			bufs[0] = pkt
			_, err := device.Write(bufs, 0)
			return err
		})
		select {
		case <-e.ctx.Done():
		case <-time.After(closeTimeout):
			// The process is not stopping. Without its packets the network is
			// down, whatever its state says.
			e.kill("packet stream ended: %v", err)
		}
	}()
	return nil
}

// sendPackets copies a queue to w. Each write is atomic, so queues can share w.
func sendPackets(w io.Writer, index int, queue tun.Queue) error {
	// A queue drops packets that do not fit, so leave room for a full batch.
	slab := make([]byte, 8*packetBatchSize)
	packets := make([]tun.ReadPacket, conn.IdealBatchSize)
	batch := make([]byte, 0, 2*packetBatchSize)
	for {
		n, err := queue.Read(slab, packets)
		batch = batch[:0]
		for _, p := range packets[:n] {
			var frameErr error
			if batch, frameErr = appendPacket(batch, index, slab[p.Offset:p.Offset+p.Size]); frameErr != nil {
				return frameErr
			}
		}
		if len(batch) > 0 {
			if _, err := w.Write(batch); err != nil {
				return err
			}
		}
		if err != nil && !errors.Is(err, tun.ErrTooManySegments) {
			return err
		}
	}
}
