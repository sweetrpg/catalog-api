package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"time"

	"github.com/sweetrpg/common.go/logging"
)

// shutdownTimeout bounds the drain of in-flight requests after SIGTERM. It sits under the pod's
// 45 s terminationGracePeriodSeconds, which already spends 10 s in the preStop sleep.
const shutdownTimeout = 25 * time.Second

// readHeaderTimeout bounds how long a client may take to send its request headers.
const readHeaderTimeout = 10 * time.Second

// newServer wraps handler in the service's http.Server settings.
func newServer(handler http.Handler) *http.Server {
	return &http.Server{Handler: handler, ReadHeaderTimeout: readHeaderTimeout}
}

// serve runs srv on ln until ctx is cancelled (SIGTERM or SIGINT in main), then stops accepting
// connections and waits up to timeout for in-flight requests to finish. It returns nil on a
// clean drain, so main can return and run its deferred cleanup.
func serve(ctx context.Context, srv *http.Server, ln net.Listener, timeout time.Duration) error {
	served := make(chan error, 1)
	go func() { served <- srv.Serve(ln) }()

	select {
	case err := <-served:
		return err
	case <-ctx.Done():
	}

	logging.Logger.Info("Shutting down: draining in-flight requests", "timeout", timeout.String())
	drainCtx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := srv.Shutdown(drainCtx); err != nil {
		_ = srv.Close()
		return err
	}
	if err := <-served; err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
