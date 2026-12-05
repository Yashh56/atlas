package deploy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

func TestHTTPHealthCheck_Success(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Use the generic function. Note: for tests we'll need to mock the delay if we want it fast,
	// but success should be immediate.
	err := HTTPHealthCheck(ctx, server.URL, http.StatusOK)
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
}

func TestHTTPHealthCheck_RecoversFrom503(t *testing.T) {
	var attempts int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := atomic.AddInt32(&attempts, 1)
		if current < 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// In a real test, this would take ~2 seconds due to the sleep, which is acceptable for a single test.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := HTTPHealthCheck(ctx, server.URL, http.StatusOK)
	if err != nil {
		t.Fatalf("expected recovery and nil error, got %v", err)
	}

	if atomic.LoadInt32(&attempts) != 2 {
		t.Errorf("expected exactly 2 attempts, got %d", attempts)
	}
}

func TestHTTPHealthCheck_PersistentFailure(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()

	// We don't want to wait 30s in test (5 retries with backoff), so we cancel early via context
	ctx, cancel := context.WithTimeout(context.Background(), 1*time.Millisecond)
	defer cancel()

	err := HTTPHealthCheck(ctx, server.URL, http.StatusOK)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}
}

func TestHTTPHealthCheck_404Retries(t *testing.T) {
	var attempts int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&attempts, 1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	err := HTTPHealthCheck(ctx, server.URL, http.StatusOK)
	if err == nil {
		t.Fatalf("expected error, got nil")
	}

	if atomic.LoadInt32(&attempts) <= 1 {
		t.Errorf("expected >1 attempt for 404, got %d", atomic.LoadInt32(&attempts))
	}
}

func TestHTTPHealthCheckWithOptions_CustomPath(t *testing.T) {
	var gotPath string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		if r.URL.Path == "/api/health" {
			w.WriteHeader(http.StatusOK)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	// Base URL with trailing slash + path with leading slash should join cleanly.
	err := HTTPHealthCheckWithOptions(ctx, server.URL+"/", HealthCheckOptions{
		Path: "/api/health",
	})
	if err != nil {
		t.Fatalf("expected nil, got %v", err)
	}
	if gotPath != "/api/health" {
		t.Errorf("got request path %q, want %q", gotPath, "/api/health")
	}
}

func TestHTTPHealthCheckWithOptions_MultipleStatuses(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	err := HTTPHealthCheckWithOptions(ctx, server.URL, HealthCheckOptions{
		ExpectedStatuses: []int{http.StatusOK, http.StatusNoContent},
	})
	if err != nil {
		t.Fatalf("expected nil for 204 when [200, 204] allowed, got %v", err)
	}
}

func TestHTTPHealthCheckWithOptions_CustomTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(150 * time.Millisecond)
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	// Context is generous, but per-request Timeout is 30ms so each attempt times out.
	// Keep context short enough so the retry loop terminates quickly.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()

	err := HTTPHealthCheckWithOptions(ctx, server.URL, HealthCheckOptions{
		Timeout: 30 * time.Millisecond,
	})
	if err == nil {
		t.Fatal("expected timeout error, got nil")
	}
}
