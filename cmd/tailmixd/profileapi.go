package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"sync"
	"sync/atomic"

	"github.com/maisem/tailmix/operator"
	tailmixprofile "github.com/maisem/tailmix/profile"
	"github.com/maisem/tailmix/profilesocket"
	"tailscale.com/ipn/ipnlocal"
)

type profileAPIServer struct {
	cancel context.CancelFunc
	done   chan error
	path   string
	close  io.Closer
}

type profileAPIGroup struct {
	ctx       context.Context
	dir       string
	operators *atomic.Pointer[operator.Set]
	stderr    io.Writer
	mu        sync.Mutex
	servers   map[string]profileAPIServer
	errs      chan error
}

func newProfileAPIGroup(ctx context.Context, dir string, operators *atomic.Pointer[operator.Set], stderr io.Writer) *profileAPIGroup {
	return &profileAPIGroup{
		ctx:       ctx,
		dir:       dir,
		operators: operators,
		stderr:    stderr,
		servers:   map[string]profileAPIServer{},
		errs:      make(chan error, 64),
	}
}

func (g *profileAPIGroup) Errors() <-chan error { return g.errs }

func (g *profileAPIGroup) Start(rp runtimeProfile) error {
	provider, ok := rp.Engine.(tailmixprofile.LocalBackendProvider)
	if !ok {
		return fmt.Errorf("profile %q engine does not expose its LocalBackend", rp.State.ID)
	}
	backend, err := provider.LocalBackend()
	if err != nil {
		return fmt.Errorf("profile %q LocalBackend: %w", rp.State.ID, err)
	}
	return g.serve(rp.State.ID, backend)
}

func (g *profileAPIGroup) serve(profileID string, backend *ipnlocal.LocalBackend) error {
	path, err := profilesocket.Path(g.dir, profileID)
	if err != nil {
		return err
	}
	listener, err := profilesocket.Listen(path)
	if err != nil {
		return fmt.Errorf("listen on profile %q LocalAPI socket %s: %w", profileID, path, err)
	}
	logf := prefixedLogf(g.stderr, profileID+"-api")
	server := newProfileLocalAPIServer(logf, backend)
	serverCtx, cancel := context.WithCancel(g.ctx)
	split := splitOperators(listener, g.operators, backend, logf)
	var others net.Listener = split.others
	closer := io.Closer(split)
	done := make(chan error, 1)

	g.mu.Lock()
	if _, exists := g.servers[profileID]; exists {
		g.mu.Unlock()
		cancel()
		_ = closer.Close()
		return fmt.Errorf("profile %q LocalAPI is already running", profileID)
	}
	g.servers[profileID] = profileAPIServer{cancel: cancel, done: done, path: path, close: closer}
	g.mu.Unlock()

	fmt.Fprintf(g.stderr, "profile %s LocalAPI socket %s\n", profileID, path)
	go func() {
		err := server.Run(serverCtx, others)
		done <- err
		if err != nil && serverCtx.Err() == nil {
			select {
			case g.errs <- fmt.Errorf("serve profile %q LocalAPI: %w", profileID, err):
			case <-g.ctx.Done():
			}
		}
	}()
	return nil
}

func (g *profileAPIGroup) Stop(profileID string) error {
	g.mu.Lock()
	server, ok := g.servers[profileID]
	if ok {
		delete(g.servers, profileID)
	}
	g.mu.Unlock()
	if !ok {
		return nil
	}
	server.cancel()
	_ = server.close.Close()
	err := <-server.done
	removeErr := removeControlSocket(server.path)
	if errors.Is(removeErr, os.ErrNotExist) {
		removeErr = nil
	}
	if err != nil && !errors.Is(err, context.Canceled) && !errors.Is(err, net.ErrClosed) {
		return errors.Join(err, removeErr)
	}
	return removeErr
}

func (g *profileAPIGroup) Close() error {
	g.mu.Lock()
	ids := make([]string, 0, len(g.servers))
	for profileID := range g.servers {
		ids = append(ids, profileID)
	}
	g.mu.Unlock()
	var errs []error
	for _, profileID := range ids {
		if err := g.Stop(profileID); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}
