// Package relogin renews a profile's login, which gives its node key a new
// expiry date.
package relogin

import (
	"context"
	"errors"

	"tailscale.com/client/local"
)

// Start asks the profile's control server for a new login of the same node and
// calls show with the page the user must open. The network stays connected
// meanwhile. It returns once show does, or once the server accepted the login
// without a page.
func Start(ctx context.Context, lc *local.Client, show func(url string) error) error {
	return run(ctx, lc, show, false)
}

// Run is like Start but waits until the user finished logging in.
func Run(ctx context.Context, lc *local.Client, show func(url string) error) error {
	return run(ctx, lc, show, true)
}

func run(ctx context.Context, lc *local.Client, show func(url string) error, wait bool) error {
	watcher, err := lc.WatchIPNBus(ctx, 0)
	if err != nil {
		return err
	}
	defer watcher.Close()
	if err := lc.StartLoginInteractive(ctx); err != nil {
		return err
	}
	shown := ""
	for {
		n, err := watcher.Next()
		if err != nil {
			return err
		}
		if n.ErrMessage != nil {
			return errors.New(*n.ErrMessage)
		}
		if n.BrowseToURL != nil && *n.BrowseToURL != "" && *n.BrowseToURL != shown {
			shown = *n.BrowseToURL
			if err := show(shown); err != nil || !wait {
				return err
			}
		}
		if n.LoginFinished != nil {
			return nil
		}
	}
}
