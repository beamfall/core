package app

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"time"

	"github.com/beamfall/core/internal/config"
	"github.com/beamfall/core/internal/server"
	"github.com/beamfall/core/internal/store"
)

// newDegradedApp wraps a store whose catalog or events database failed its
// startup integrity check (CORE-0483). Nothing else is wired: plugins, jobs
// and the API would all write to the damaged file. The process stays up and
// answers /health with 503 database_corrupt, so a restart policy does not
// loop, and the store already logged the newest backup and restore command.
func newDegradedApp(cfg config.Config, logger *slog.Logger, st *store.Store) *App {
	return &App{
		cfg:       cfg,
		store:     st,
		logger:    logger,
		addrReady: make(chan struct{}),
		degraded:  server.DegradedHandler(st),
	}
}

// runDegraded serves the degraded handler on the configured address until
// ctx ends, then closes the store. It serves plain HTTP: the TLS identity and
// remote-access carriers are not wired in this mode.
func (a *App) runDegraded(ctx context.Context) error {
	listener, err := listenTCP("tcp", a.cfg.Addr)
	if err != nil {
		return errors.Join(err, a.store.Close())
	}
	a.addrMu.Lock()
	a.addr = listener.Addr().String()
	a.addrMu.Unlock()
	close(a.addrReady)
	a.logger.Error("serving degraded: the database is corrupt; /health answers 503 database_corrupt until it is restored",
		"addr", listener.Addr().String(), "error", a.store.Corruption().Error())
	httpServer := &http.Server{Handler: a.degraded, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 60 * time.Second, IdleTimeout: 120 * time.Second}
	serveErr := make(chan error, 1)
	go func() {
		err := httpServer.Serve(listener)
		if errors.Is(err, http.ErrServerClosed) {
			err = nil
		}
		serveErr <- err
	}()
	select {
	case <-ctx.Done():
		_, err = drainHTTPServer(httpServer, serveErr, httpDrainBound)
	case err = <-serveErr:
	}
	return errors.Join(err, a.store.Close())
}
