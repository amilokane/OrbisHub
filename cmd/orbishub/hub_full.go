//go:build !agent_slim

package main

import (
	"context"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/orbishub/orbishub/internal/acme"
	"github.com/orbishub/orbishub/internal/config"
	"github.com/orbishub/orbishub/internal/db"
	"github.com/orbishub/orbishub/internal/hub"
	"github.com/orbishub/orbishub/web"
)

func runACMEIssue() error {
	return acme.ServeIssue(os.Stdin, os.Stdout)
}

func runHub(ctx context.Context, stop context.CancelFunc, args []string) error {
	cfg, e := config.LoadHub(args)
	if e != nil {
		return e
	}
	if e = os.MkdirAll(cfg.DataDir, 0700); e != nil {
		return e
	}
	dbPath := filepath.Join(cfg.DataDir, "orbishub.db")
	if _, err := os.Stat(dbPath); errors.Is(err, os.ErrNotExist) {
		legacy := filepath.Join(cfg.DataDir, "nodahub.db")
		if _, lerr := os.Stat(legacy); lerr == nil {
			dbPath = legacy
		}
	}
	s, e := db.Open(dbPath)
	if e != nil {
		return e
	}
	defer s.Close()
	if _, e = hub.BootstrapAdmin(cfg, s); e != nil {
		return e
	}
	files, e := web.DistFS()
	if e != nil {
		return e
	}
	h := hub.NewServer(cfg, s, files)
	h.OnRestart = stop
	stopScheduler := h.StartScheduler(ctx)
	defer stopScheduler()
	reqCtx, cancelReqs := context.WithCancel(context.Background())
	defer cancelReqs()
	srv := http.Server{
		Addr:              net.JoinHostPort(cfg.Host, strconv.Itoa(cfg.Port)),
		Handler:           h,
		BaseContext:       func(net.Listener) context.Context { return reqCtx },
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       90 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- srv.ListenAndServe() }()
	select {
	case e := <-done:
		cancelReqs()
		h.Close()
		return e
	case <-ctx.Done():
	}
	shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	e = srv.Shutdown(shutdown)
	cancelReqs()
	stopScheduler()
	h.Close()
	return e
}
