package main

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

const sampleQXBody = "vmess=node.example.com:443,method=chacha20-poly1305,password=uuid-1,fast-open=true,udp-relay=true,tag=Example Node,obfs=ws,obfs-uri=/,obfs-host=cdn.example.com"

func testLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func testConfig(upstream string) config {
	return config{
		listen:    "127.0.0.1:0",
		upstream:  upstream,
		userAgent: DefaultUserAgent,
		cacheTTL:  10 * time.Minute,
		timeout:   5 * time.Second,
	}
}

func TestHandleSubscriptionFetchConvertAndCache(t *testing.T) {
	var hits int32
	body := base64.StdEncoding.EncodeToString([]byte(sampleQXBody))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&hits, 1)
		if got := r.Header.Get("User-Agent"); got != DefaultUserAgent {
			t.Errorf("User-Agent = %q, want %q", got, DefaultUserAgent)
		}
		_, _ = w.Write([]byte(body))
	}))
	defer upstream.Close()

	srv := newServer(testConfig(upstream.URL), testLogger())
	handler := srv.routes()

	req := httptest.NewRequest(http.MethodGet, "/passwall-sub", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("Content-Type = %q", ct)
	}

	decoded, err := base64.StdEncoding.DecodeString(rec.Body.String())
	if err != nil {
		t.Fatalf("response base64: %v", err)
	}
	links := strings.Split(strings.TrimSpace(string(decoded)), "\n")
	if len(links) != 1 || !strings.HasPrefix(links[0], "vmess://") {
		t.Fatalf("unexpected links: %q", links)
	}
	payload, _ := base64.StdEncoding.DecodeString(strings.TrimPrefix(links[0], "vmess://"))
	var node VmessNode
	if err := json.Unmarshal(payload, &node); err != nil {
		t.Fatalf("node JSON: %v", err)
	}
	if node.Add != "node.example.com" || node.Port != "443" || node.ID != "uuid-1" {
		t.Errorf("unexpected node: %+v", node)
	}

	rec2 := httptest.NewRecorder()
	handler.ServeHTTP(rec2, req)
	if got := atomic.LoadInt32(&hits); got != 1 {
		t.Errorf("upstream hits = %d, want 1", got)
	}
	if rec2.Body.String() != rec.Body.String() {
		t.Errorf("cached response differs")
	}
}

func TestHandleSubscriptionServesStaleCacheOnError(t *testing.T) {
	var fail atomic.Bool
	body := base64.StdEncoding.EncodeToString([]byte(sampleQXBody))
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if fail.Load() {
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte("forbidden"))
			return
		}
		_, _ = w.Write([]byte(body))
	}))
	defer upstream.Close()

	srv := newServer(testConfig(upstream.URL), testLogger())
	handler := srv.routes()
	req := httptest.NewRequest(http.MethodGet, "/", nil)

	first := httptest.NewRecorder()
	handler.ServeHTTP(first, req)
	if first.Code != http.StatusOK {
		t.Fatalf("first status = %d", first.Code)
	}

	srv.mu.Lock()
	srv.cachedAt = time.Now().Add(-time.Hour)
	srv.mu.Unlock()
	fail.Store(true)

	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Header().Get("X-QX2VMess-Stale") != "true" {
		t.Errorf("expected stale 200, got code=%d header=%q", rec.Code, rec.Header().Get("X-QX2VMess-Stale"))
	}
	if rec.Body.String() != first.Body.String() {
		t.Errorf("stale body mismatch")
	}
}

func TestHandleSubscriptionUpstreamErrorWithoutCache(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusForbidden)
		_, _ = w.Write([]byte("forbidden"))
	}))
	defer upstream.Close()

	srv := newServer(testConfig(upstream.URL), testLogger())
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("status = %d, want 502", rec.Code)
	}
}

func TestHandleSubscriptionRejectsPost(t *testing.T) {
	srv := newServer(testConfig("https://upstream.example.com/subscribe"), testLogger())
	req := httptest.NewRequest(http.MethodPost, "/", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusMethodNotAllowed {
		t.Errorf("status = %d, want 405", rec.Code)
	}
}

func TestHealthz(t *testing.T) {
	srv := newServer(testConfig("https://upstream.example.com/subscribe"), testLogger())
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()
	srv.routes().ServeHTTP(rec, req)
	if rec.Code != http.StatusOK || rec.Body.String() != "ok\n" {
		t.Errorf("healthz = %d %q", rec.Code, rec.Body.String())
	}
}

func TestConfigValidate(t *testing.T) {
	cases := []config{
		{upstream: "", userAgent: DefaultUserAgent, timeout: time.Second},
		{upstream: "ftp://example.com", userAgent: DefaultUserAgent, timeout: time.Second},
		{upstream: "https://example.com", userAgent: "", timeout: time.Second},
		{upstream: "https://example.com", userAgent: DefaultUserAgent, cacheTTL: -time.Second, timeout: time.Second},
		{upstream: "https://example.com", userAgent: DefaultUserAgent, timeout: 0},
	}
	for i, cfg := range cases {
		if err := cfg.validate(); err == nil {
			t.Errorf("case %d: expected validation error", i)
		}
	}
	if err := testConfig("https://example.com").validate(); err != nil {
		t.Errorf("valid config rejected: %v", err)
	}
}
