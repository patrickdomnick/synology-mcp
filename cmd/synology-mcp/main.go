// Command synology-mcp serves Synology tools over MCP (streamable HTTP).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/patrickdomnick/synology-mcp/internal/config"
	"github.com/patrickdomnick/synology-mcp/internal/dsm"
	"github.com/patrickdomnick/synology-mcp/internal/server"
)

// version is set at build time with -ldflags "-X main.version=...".
var version = "dev"

func main() {
	var err error
	if len(os.Args) > 1 && os.Args[1] == "healthcheck" {
		err = healthcheck()
	} else {
		err = serve()
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "synology-mcp:", err)
		os.Exit(1)
	}
}

func serve() error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	log := slog.New(slog.NewJSONHandler(os.Stderr, nil))
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return err
	}
	var client *dsm.Client
	if len(cfg.Missing) > 0 {
		log.Warn("upstream not configured", "missing", cfg.Missing)
	} else {
		client, err = dsm.NewClient(cfg, log)
		if err != nil {
			return err
		}
	}

	mode := "read-only"
	if cfg.AllowWrites {
		mode = "read-write"
	}

	srv := &http.Server{
		Addr:              cfg.ListenAddr,
		Handler:           server.Handler(cfg, client, version, log),
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}
	errc := make(chan error, 1)
	go func() { errc <- srv.ListenAndServe() }()
	log.Info("listening", "addr", cfg.ListenAddr, "version", version, "mode", mode)

	select {
	case err := <-errc:
		if client != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if cerr := client.Close(closeCtx); cerr != nil {
				log.Warn("dsm logout failed", "error", cerr)
			}
		}
		return err
	case <-ctx.Done():
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, context.DeadlineExceeded) {
		if client != nil {
			_ = client.Close(shutdownCtx)
		}
		return err
	}
	if client != nil {
		if err := client.Close(shutdownCtx); err != nil {
			log.Warn("dsm logout failed", "error", err)
		}
	}
	return nil
}

// healthcheck lets the container probe itself; the image has no shell or curl.
func healthcheck() error {
	_, port, err := net.SplitHostPort(config.ListenAddr(os.Getenv))
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://" + net.JoinHostPort("127.0.0.1", port) + "/healthz")
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("unhealthy: %s", resp.Status)
	}
	return nil
}
