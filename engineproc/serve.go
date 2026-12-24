package engineproc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/maisem/tailmix/operator"
	"github.com/maisem/tailmix/profile"
	"github.com/maisem/tailmix/tunmux"
	"tailscale.com/ipn/ipnlocal"
)

// shutdownTimeout bounds how long an engine process outlives its daemon.
const shutdownTimeout = 5 * time.Second

// LocalAPIFunc serves a profile's LocalAPI until the returned closer is
// closed. The operator set can change while it serves.
type LocalAPIFunc func(socketDir, profileID string, backend *ipnlocal.LocalBackend, operators *atomic.Pointer[operator.Set]) (io.Closer, error)

// Main runs the process as an engine process and returns when the daemon is
// done with it.
func Main(serveLocalAPI LocalAPIFunc) error {
	in, out := os.Stdin, os.Stdout
	// Standard output carries the protocol. Keep stray prints out of it.
	os.Stdout = os.Stderr
	// The daemon decides when to stop. A terminal or a service manager signals
	// both processes, and an engine leaving first would look like a crash.
	// signal.Ignore would be inherited by SSH sessions.
	signal.Notify(make(chan os.Signal, 1), os.Interrupt, syscall.SIGTERM)
	s := &server{serveLocalAPI: serveLocalAPI, stderr: os.Stderr}
	conn := &pipeConn{Reader: in, w: out, closeFn: func() error { return errors.Join(in.Close(), out.Close()) }}
	return s.serve(conn)
}

type server struct {
	serveLocalAPI LocalAPIFunc
	stderr        io.Writer

	mu        sync.Mutex
	engine    *profile.TSNetEngine
	tun       *tunmux.ChanTUN
	localAPI  io.Closer
	operators atomic.Pointer[operator.Set]

	statusMu  sync.Mutex
	statusSeq uint64
}

func (s *server) serve(conn *pipeConn) error {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /start", s.start)
	mux.HandleFunc("GET /watch", s.withEngine(s.watch))
	mux.HandleFunc("GET /health", s.withEngine(s.health))
	mux.HandleFunc("POST /packets", s.withEngine(s.packets))
	mux.HandleFunc("POST /dial", s.withEngine(s.dial))
	mux.HandleFunc("POST /dns", s.withEngine(s.dns))
	mux.HandleFunc("POST /route-all", s.withEngine(s.routeAll))
	mux.HandleFunc("POST /exit-node", s.withEngine(s.exitNode))
	mux.HandleFunc("POST /inbound", s.withEngine(s.inbound))
	mux.HandleFunc("POST /operators", s.withEngine(s.setOperators))
	h2 := &http.Server{
		Handler:   mux,
		Protocols: unencryptedHTTP2(),
		HTTP2: &http.HTTP2Config{
			MaxConcurrentStreams:          maxStreams,
			MaxReadFrameSize:              maxFrameSize,
			MaxReceiveBufferPerConnection: connWindow,
			MaxReceiveBufferPerStream:     streamWindow,
		},
	}
	// Serve returns once the listener's only connection is closed.
	_ = h2.Serve(newPipeListener(conn))
	// The daemon closed its end or died. Never linger: a new process for the
	// same network must not find this one still using its identity.
	exitAfter(shutdownTimeout)
	return s.close()
}

func (s *server) close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	var errs []error
	if s.localAPI != nil {
		errs = append(errs, s.localAPI.Close())
	}
	if s.engine != nil {
		errs = append(errs, s.engine.Close())
	}
	if s.tun != nil {
		errs = append(errs, s.tun.Close())
	}
	return errors.Join(errs...)
}

func (s *server) logf(prefix string) func(string, ...any) {
	return func(format string, args ...any) {
		fmt.Fprintf(s.stderr, "[%s] %s\n", prefix, fmt.Sprintf(format, args...))
	}
}

func (s *server) start(w http.ResponseWriter, r *http.Request) {
	var req startRequest
	if !decode(w, r, &req) {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.engine != nil {
		http.Error(w, "engine already started", http.StatusConflict)
		return
	}
	logf := s.logf(req.ProfileID)
	cfg := profile.TSNetConfig{
		ProfileID:      req.ProfileID,
		Alias:          req.Alias,
		Dir:            req.Dir,
		AuthKey:        req.AuthKey,
		MagicDNSSuffix: req.MagicDNSSuffix,
		UserLogf:       logf,
		LogUpload:      req.LogUpload,
		LogUploadURL:   req.LogUploadURL,
		AllowInbound:   req.AllowInbound,
	}
	if req.Verbose {
		cfg.Logf = logf
	}
	if req.TUNQueues > 0 {
		s.tun = tunmux.NewChanTUN(req.TUNName, req.TUNQueues)
		cfg.Tun = s.tun
	}
	ops, _ := operator.ParseValid(req.Operators)
	s.operators.Store(ops)
	engine := profile.NewTSNetEngine(cfg)
	// The engine outlives this request.
	if err := engine.Start(context.Background()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.engine = engine
	backend, err := engine.LocalBackend()
	if err == nil {
		s.localAPI, err = s.serveLocalAPI(req.SocketDir, req.ProfileID, backend, &s.operators)
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.replyStatus(w, r, engine)
}

type engineHandler func(http.ResponseWriter, *http.Request, *profile.TSNetEngine)

func (s *server) withEngine(h engineHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		engine := s.engine
		s.mu.Unlock()
		if engine == nil {
			http.Error(w, "engine is not started", http.StatusConflict)
			return
		}
		h(w, r, engine)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(r.Body).Decode(v); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func (s *server) status(ctx context.Context, engine *profile.TSNetEngine) (statusUpdate, error) {
	s.statusMu.Lock()
	defer s.statusMu.Unlock()
	status, err := engine.Status(ctx)
	if err != nil {
		return statusUpdate{}, err
	}
	s.statusSeq++
	return statusUpdate{Seq: s.statusSeq, Status: status}, nil
}

func (s *server) replyStatus(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	update, err := s.status(r.Context(), engine)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	json.NewEncoder(w).Encode(update)
}

// watch streams the engine's status each time it changes.
func (s *server) watch(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	flush := http.NewResponseController(w).Flush
	if err := flush(); err != nil {
		return
	}
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	changed := make(chan struct{}, 1)
	done := make(chan error, 1)
	go func() {
		done <- engine.WatchUpdates(ctx, func() {
			select {
			case changed <- struct{}{}:
			default: // a status not read yet will include this change
			}
		})
	}()
	enc := json.NewEncoder(w)
	for {
		select {
		case <-changed:
			update, err := s.status(ctx, engine)
			if err != nil || enc.Encode(update) != nil || flush() != nil {
				return
			}
		case <-done:
			return
		}
	}
}

// health answers once it could read the engine's state, which a deadlocked
// engine never lets it do.
func (s *server) health(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	if _, err := engine.Status(r.Context()); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
	}
}

func (s *server) packets(w http.ResponseWriter, r *http.Request, _ *profile.TSNetEngine) {
	if s.tun == nil {
		http.Error(w, "engine has no TUN", http.StatusConflict)
		return
	}
	flush := http.NewResponseController(w).Flush
	if err := flush(); err != nil {
		return
	}
	go readPackets(r.Body, s.tun.InjectOutbound)
	batch := make([]byte, 0, 2*packetBatchSize)
	for {
		var pkt tunmux.Packet
		var ok bool
		select {
		case <-r.Context().Done():
			return
		case pkt, ok = <-s.tun.Inbound():
		}
		batch = batch[:0]
	fill:
		for {
			if !ok {
				return
			}
			// A ChanTUN packet always fits in a frame.
			batch, _ = appendPacket(batch, 0, pkt.Bytes())
			pkt.Release()
			if len(batch) >= packetBatchSize {
				break
			}
			select {
			case pkt, ok = <-s.tun.Inbound():
			default:
				break fill
			}
		}
		if _, err := w.Write(batch); err != nil {
			return
		}
		if err := flush(); err != nil {
			return
		}
	}
}

func (s *server) dial(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	network := r.FormValue("network")
	conn, err := engine.Dial(r.Context(), network, r.FormValue("addr"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	defer conn.Close()
	flush := http.NewResponseController(w).Flush
	if err := flush(); err != nil {
		return
	}
	stop := context.AfterFunc(r.Context(), func() { conn.Close() })
	defer stop()
	go func() {
		copyFromStream(conn, r.Body, isDatagram(network))
		conn.Close()
	}()
	copyToStream(w, conn, isDatagram(network), flush)
}

func (s *server) dns(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	var req dnsRequest
	if !decode(w, r, &req) {
		return
	}
	response, err := engine.QueryDNSContext(r.Context(), req.Name, req.Type)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadGateway)
		return
	}
	w.Write(response)
}

func (s *server) routeAll(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	var req routeAllRequest
	if !decode(w, r, &req) {
		return
	}
	if err := engine.SetRouteAll(r.Context(), req.Enabled); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.replyStatus(w, r, engine)
}

func (s *server) exitNode(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	var req exitNodeRequest
	if !decode(w, r, &req) {
		return
	}
	if err := engine.SetExitNodeIP(r.Context(), req.PeerIP); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	s.replyStatus(w, r, engine)
}

func (s *server) inbound(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	var req inboundRequest
	if !decode(w, r, &req) {
		return
	}
	engine.SetAllowInbound(req.Allow)
	s.replyStatus(w, r, engine)
}

func (s *server) setOperators(w http.ResponseWriter, r *http.Request, engine *profile.TSNetEngine) {
	var req operatorsRequest
	if !decode(w, r, &req) {
		return
	}
	ops, _ := operator.ParseValid(req.Operators)
	s.operators.Store(ops)
	s.replyStatus(w, r, engine)
}
