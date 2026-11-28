package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"
	_ "time/tzdata" // the distroless image has no zoneinfo

	"github.com/nemesis398/hlidskjalf/internal/beszel"
	"github.com/nemesis398/hlidskjalf/internal/config"
	"github.com/nemesis398/hlidskjalf/internal/inventory"
	"github.com/nemesis398/hlidskjalf/internal/kuma"
	"github.com/nemesis398/hlidskjalf/internal/state"
	"github.com/nemesis398/hlidskjalf/internal/web"
)

// runServe implements "serve --config PATH": it loads the configuration,
// polls Beszel and Kuma into memory and serves the screens on listen until
// SIGTERM or SIGINT.
func runServe(args []string) int {
	fl := flag.NewFlagSet("serve", flag.ContinueOnError)
	fl.SetOutput(stderr)
	path := fl.String("config", "", "path of the configuration file")
	if err := fl.Parse(args); err != nil || *path == "" || fl.NArg() != 0 {
		fmt.Fprintln(stderr, "usage: hlidskjalf serve --config PATH")
		return 64
	}
	cfg, err := config.Load(*path)
	if err != nil {
		fmt.Fprintln(stderr, "hlidskjalf serve:", err)
		return 78
	}

	// The inventory is rendered ahead of time; the hub reads what that wrote.
	var inv inventory.Inventory
	if cfg.Inventory != "" {
		inv, err = inventory.ReadRendered(cfg.Inventory)
		if err != nil {
			fmt.Fprintln(stderr, "hlidskjalf serve:", err)
			return 78
		}
	}

	// Every secret comes from the environment; an unset or empty one is a
	// configuration error, not a hub that serves 403 or polls without a key.
	for _, env := range []string{cfg.Beszel.TokenEnv, cfg.Kuma.APIKeyEnv, cfg.EdgeSecretEnv} {
		if os.Getenv(env) == "" {
			fmt.Fprintf(stderr, "hlidskjalf serve: %s is empty\n", env)
			return 78
		}
	}
	token := os.Getenv(cfg.Beszel.TokenEnv)
	expiry, err := beszel.TokenExpiry(token)
	if err != nil {
		slog.Warn("serve: the Beszel token's expiry is unknown", "err", err)
	}
	hc := &http.Client{Timeout: 10 * time.Second}
	bc := beszel.New(cfg.Beszel.URL, token, hc)
	kc := kuma.New(cfg.Kuma.URL, hc).WithAPIKey(os.Getenv(cfg.Kuma.APIKeyEnv))
	st := state.New(state.Options{
		Systems:     bc,
		Stats:       bc,
		Status:      kc,
		StatusPages: cfg.Kuma.StatusPages,
		TokenExpiry: expiry,
	})

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	polled := make(chan struct{})
	go func() {
		defer close(polled)
		st.Run(ctx)
	}()

	// Shutdown waits for every handler; an open event stream ends only when
	// told, so the hook closes stopping and the streams return at once.
	stopping := make(chan struct{})
	srv := &http.Server{
		Addr:              cfg.Listen,
		Handler:           web.NewServer(cfg, st, web.WithInventory(inv), web.WithStop(stopping)),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      30 * time.Second,
		IdleTimeout:       120 * time.Second,
	}
	srv.RegisterOnShutdown(func() { close(stopping) })
	served := make(chan error, 1)
	go func() { served <- srv.ListenAndServe() }()
	slog.Info("serve: listening", "addr", cfg.Listen)

	code := 0
	select {
	case err := <-served:
		fmt.Fprintln(stderr, "hlidskjalf serve:", err)
		code = 1
	case <-ctx.Done():
		shut, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := srv.Shutdown(shut); err != nil && !errors.Is(err, http.ErrServerClosed) {
			fmt.Fprintln(stderr, "hlidskjalf serve: shutdown:", err)
			code = 1
		}
	}
	stop()
	<-polled
	return code
}
