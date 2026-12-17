package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const maxBodySize = 8 << 20 // 8 MiB

type config struct {
	listen    string
	upstream  string
	userAgent string
	cacheTTL  time.Duration
	timeout   time.Duration
}

func (c config) validate() error {
	if c.upstream == "" {
		return errors.New("missing required -upstream flag")
	}
	u, err := url.Parse(c.upstream)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return fmt.Errorf("invalid -upstream URL %q", c.upstream)
	}
	if c.userAgent == "" {
		return errors.New("-user-agent must not be empty")
	}
	if c.cacheTTL < 0 {
		return errors.New("-cache-ttl must not be negative")
	}
	if c.timeout <= 0 {
		return errors.New("-timeout must be greater than zero")
	}
	return nil
}

type server struct {
	cfg    config
	logger *slog.Logger
	client *http.Client

	mu       sync.Mutex
	cache    []byte
	cachedAt time.Time
}

func newServer(cfg config, logger *slog.Logger) *server {
	return &server{
		cfg:    cfg,
		logger: logger,
		client: &http.Client{Timeout: cfg.timeout},
	}
}

func (s *server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/healthz", s.handleHealth)
	mux.HandleFunc("/", s.handleSubscription)
	return mux
}

func (s *server) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodGet {
		_, _ = io.WriteString(w, "ok\n")
	}
}

func (s *server) handleSubscription(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	data, stale, err := s.getSubscription()
	if err != nil {
		s.logger.Error("serving subscription failed", "error", err)
		http.Error(w, "failed to fetch or convert upstream subscription", http.StatusBadGateway)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Length", strconv.Itoa(len(data)))
	if stale {
		w.Header().Set("X-QX2VMess-Stale", "true")
	}
	w.WriteHeader(http.StatusOK)
	if r.Method == http.MethodHead {
		return
	}
	_, _ = w.Write(data)
}

func (s *server) getSubscription() ([]byte, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.cfg.cacheTTL > 0 && s.cache != nil && time.Since(s.cachedAt) < s.cfg.cacheTTL {
		return s.cache, false, nil
	}

	data, err := s.fetch()
	if err != nil {
		if s.cfg.cacheTTL > 0 && s.cache != nil {
			s.logger.Warn("upstream fetch failed, serving stale cache",
				"error", err, "cache_time", s.cachedAt)
			return s.cache, true, nil
		}
		return nil, false, err
	}

	s.cache = data
	s.cachedAt = time.Now()
	s.logger.Debug("subscription converted", "bytes", len(data))
	return data, false, nil
}

func (s *server) fetch() ([]byte, error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, s.cfg.upstream, nil)
	if err != nil {
		return nil, fmt.Errorf("creating upstream request: %w", err)
	}
	req.Header.Set("User-Agent", s.cfg.userAgent)
	req.Header.Set("Accept", "*/*")

	resp, err := s.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("fetching upstream subscription: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return nil, fmt.Errorf("upstream returned HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBodySize+1))
	if err != nil {
		return nil, fmt.Errorf("reading upstream response: %w", err)
	}
	if len(body) > maxBodySize {
		return nil, fmt.Errorf("upstream response exceeds %d bytes", maxBodySize)
	}

	converted, err := ConvertSubscription(body)
	if err != nil {
		return nil, fmt.Errorf("converting subscription: %w", err)
	}
	return converted, nil
}

func run(cfg config, logger *slog.Logger) error {
	if err := cfg.validate(); err != nil {
		return err
	}
	if cfg.userAgent == "" {
		cfg.userAgent = DefaultUserAgent
	}

	srv := newServer(cfg, logger)
	httpServer := &http.Server{
		Addr:              cfg.listen,
		Handler:           srv.routes(),
		ReadHeaderTimeout: 5 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	errCh := make(chan error, 1)
	go func() {
		logger.Info("listening", "addr", cfg.listen, "upstream", cfg.upstream)
		errCh <- httpServer.ListenAndServe()
	}()

	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-ctx.Done():
		logger.Info("shutting down")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			return err
		}
		return nil
	}
}

func main() {
	var cfg config
	flag.StringVar(&cfg.listen, "listen", "127.0.0.1:18081", "address to listen on")
	flag.StringVar(&cfg.upstream, "upstream", "", "Quantumult X subscription URL to fetch (required)")
	flag.StringVar(&cfg.userAgent, "user-agent", DefaultUserAgent, "User-Agent sent to upstream")
	flag.DurationVar(&cfg.cacheTTL, "cache-ttl", 10*time.Minute, "in-memory cache TTL (0 disables caching)")
	flag.DurationVar(&cfg.timeout, "timeout", 15*time.Second, "upstream HTTP timeout")
	installServiceFlag := flag.Bool("install-service", false, "install/update and start the systemd service using these flags (Linux, root)")
	uninstallServiceFlag := flag.Bool("uninstall-service", false, "stop, disable and remove the systemd service (Linux, root)")
	serviceName := flag.String("service-name", defaultServiceName, "systemd service name")
	serviceBinary := flag.String("service-binary", "", "path to install the service binary (default: /usr/local/bin/<service-name>)")
	flag.Parse()

	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

	var err error
	switch {
	case *installServiceFlag && *uninstallServiceFlag:
		err = errors.New("cannot use -install-service and -uninstall-service together")
	case *installServiceFlag:
		err = installSystemdCommand(cfg, *serviceName, *serviceBinary, logger)
	case *uninstallServiceFlag:
		err = uninstallSystemdCommand(*serviceName, *serviceBinary, logger)
	default:
		err = run(cfg, logger)
	}
	if err != nil {
		logger.Error("qx2vmess-server failed", "error", err)
		os.Exit(1)
	}
}
