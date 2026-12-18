// Package app assembles Cotton Cloud: the store, the reconcilers and the AWS
// facade behind one HTTP server.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/aws/sts"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/server"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type App struct {
	Config  Config
	Store   *store.Store
	Manager *reconcile.Manager
	Facade  *aws.Facade
	Server  *server.Server
}

// New opens the store and builds every component, without starting them.
func New(cfg Config) (*App, error) {
	if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
		return nil, err
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "state.db"))
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	id := aws.Identity{AccountID: cfg.AccountID, Region: cfg.Region, Partition: "aws"}

	a := &App{
		Config:  cfg,
		Store:   st,
		Manager: reconcile.NewManager(st, reconcile.Options{}),
		Facade:  aws.NewFacade(id),
	}
	a.Facade.AddQuery(sts.New(id))
	a.Server = server.New(cfg.Listen, a.Facade)
	return a, nil
}

// Run serves the API and reconciles until ctx is cancelled.
func (a *App) Run(ctx context.Context) error {
	if err := a.Server.Start(); err != nil {
		return err
	}
	done := make(chan struct{})
	go func() {
		a.Manager.Run(ctx)
		close(done)
	}()
	slog.Info("cotton cloud ready", "api", "http://"+a.Server.Addr(), "data", a.Config.DataDir)

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.Server.Shutdown(shutdownCtx)
	<-done
	return a.Store.Close()
}
