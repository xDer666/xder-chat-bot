// Command xder-server starts the local XDerChatBot HTTP(S) server.
package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"xder-chat-bot/server/internal/api"
	"xder-chat-bot/server/internal/config"
	"xder-chat-bot/server/internal/localcert"
)

const gracefulShutdownTimeout = 30 * time.Second

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	if err := run(logger); err != nil {
		logger.Error("XDer server stopped with an error", "error", err)
		os.Exit(1)
	}
}

func loadTLSConfig(logger *slog.Logger) (*tls.Config, error) {
	if config.HTTPSDisabled() {
		return nil, nil
	}
	set, err := localcert.Ensure(false, true)
	if err != nil {
		if config.HTTPSForced() {
			return nil, fmt.Errorf("prepare HTTPS certificates: %w", err)
		}
		logger.Warn("Could not prepare HTTPS certificates; falling back to HTTP", "error", err)
		return nil, nil
	}
	certPEM, err := os.ReadFile(set.Cert)
	if err != nil {
		if config.HTTPSForced() {
			return nil, fmt.Errorf("read HTTPS certificate: %w", err)
		}
		logger.Warn("Could not read HTTPS certificate; falling back to HTTP", "error", err)
		return nil, nil
	}
	keyPEM, err := os.ReadFile(set.Key)
	if err != nil {
		if config.HTTPSForced() {
			return nil, fmt.Errorf("read HTTPS private key: %w", err)
		}
		logger.Warn("Could not read HTTPS private key; falling back to HTTP", "error", err)
		return nil, nil
	}
	pair, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		if config.HTTPSForced() {
			return nil, fmt.Errorf("load HTTPS certificate pair: %w", err)
		}
		logger.Warn("Could not load HTTPS certificate pair; falling back to HTTP", "error", err)
		return nil, nil
	}
	return &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{pair},
	}, nil
}

// resolveWebRoot finds the built frontend without assuming a working
// directory or a particular packaging layout. Environment override wins; then
// development paths relative to cwd, then layouts relative to the executable
// (adjacent web/dist, parent web/dist, repo-style ../../web/dist and
// ../../apps/web/dist). Only directories with an index.html are returned.
func resolveWebRoot() string {
	candidates := make([]string, 0, 8)
	if raw, ok := os.LookupEnv("XDER_WEB_ROOT"); ok && strings.TrimSpace(raw) != "" {
		candidates = append(candidates, raw)
	}
	if cwd, err := os.Getwd(); err == nil {
		candidates = append(candidates,
			filepath.Join(cwd, "apps", "web", "dist"),
			filepath.Join(cwd, "web", "dist"),
			filepath.Join(cwd, "..", "web", "dist"),
			filepath.Join(cwd, "..", "..", "web", "dist"),
			filepath.Join(cwd, "..", "..", "apps", "web", "dist"),
		)
	}
	if executable, err := os.Executable(); err == nil {
		dir := filepath.Dir(executable)
		candidates = append(candidates,
			filepath.Join(dir, "web", "dist"),
			filepath.Join(dir, "..", "web", "dist"),
			filepath.Join(dir, "..", "..", "web", "dist"),
			filepath.Join(dir, "..", "..", "apps", "web", "dist"),
		)
	}
	seen := make(map[string]struct{}, len(candidates))
	for _, candidate := range candidates {
		if strings.TrimSpace(candidate) == "" {
			continue
		}
		absolute, err := filepath.Abs(candidate)
		if err != nil {
			continue
		}
		if _, duplicate := seen[absolute]; duplicate {
			continue
		}
		seen[absolute] = struct{}{}
		info, err := os.Stat(filepath.Join(absolute, "index.html"))
		if err == nil && !info.IsDir() {
			return absolute
		}
	}
	return ""
}

func run(logger *slog.Logger) error {
	dataDir, err := config.ReadDataDir()
	if err != nil {
		return fmt.Errorf("read data directory: %w", err)
	}
	port, err := config.ReadPort()
	if err != nil {
		return fmt.Errorf("read port: %w", err)
	}
	host := config.ReadListenHost()
	allowLAN := config.ReadLANEnabled()
	tlsConfig, err := loadTLSConfig(logger)
	if err != nil {
		return err
	}
	webRoot := resolveWebRoot()

	app, err := api.New(api.Options{
		DataDir:   dataDir,
		AllowLAN:  allowLAN,
		WebRoot:   webRoot,
		WarmVoice: true,
	})
	if err != nil {
		return fmt.Errorf("initialize server: %w", err)
	}

	address := net.JoinHostPort(host, strconv.Itoa(port))
	listener, err := net.Listen("tcp", address)
	if err != nil {
		_ = app.Close()
		return fmt.Errorf("listen on %s: %w", address, err)
	}
	httpServer := &http.Server{
		Addr:              address,
		Handler:           app.Handler(),
		TLSConfig:         tlsConfig,
		ReadHeaderTimeout: 10 * time.Second,
	}
	scheme := "http"
	if tlsConfig != nil {
		scheme = "https"
	}
	logger.Info("XDer server listening", "scheme", scheme, "address", address, "lanEnabled", allowLAN, "webRoot", webRoot)

	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(signals)

	serveDone := make(chan error, 1)
	go func() {
		if tlsConfig != nil {
			serveDone <- httpServer.ServeTLS(listener, "", "")
			return
		}
		serveDone <- httpServer.Serve(listener)
	}()

	select {
	case serveErr := <-serveDone:
		closeErr := app.Close()
		if serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			if closeErr != nil {
				return errors.Join(fmt.Errorf("serve HTTP: %w", serveErr), fmt.Errorf("close server: %w", closeErr))
			}
			return fmt.Errorf("serve HTTP: %w", serveErr)
		}
		if closeErr != nil {
			return fmt.Errorf("close server: %w", closeErr)
		}
		return nil
	case received := <-signals:
		logger.Info("Shutdown signal received", "signal", received.String())
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), gracefulShutdownTimeout)
	defer cancel()
	shutdownDone := make(chan error, 1)
	closeDone := make(chan error, 1)
	go func() { shutdownDone <- httpServer.Shutdown(shutdownCtx) }()
	go func() { closeDone <- app.Close() }()

	var shutdownErr error
	var closeErr error
	for completed := 0; completed < 2; completed++ {
		select {
		case err := <-shutdownDone:
			shutdownErr = err
			if err != nil {
				// Let handlers stuck in a non-generation request observe a
				// closed client connection so API.Close can finish.
				_ = httpServer.Close()
			}
		case err := <-closeDone:
			closeErr = err
		}
	}
	serveResult := <-serveDone
	if serveResult != nil && !errors.Is(serveResult, http.ErrServerClosed) && shutdownErr == nil {
		shutdownErr = serveResult
	}
	if shutdownErr != nil && closeErr != nil {
		return errors.Join(fmt.Errorf("shutdown HTTP server: %w", shutdownErr), fmt.Errorf("close server: %w", closeErr))
	}
	if shutdownErr != nil {
		return fmt.Errorf("shutdown HTTP server: %w", shutdownErr)
	}
	if closeErr != nil {
		return fmt.Errorf("close server: %w", closeErr)
	}
	return nil
}
