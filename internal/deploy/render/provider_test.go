package render_test

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/deploy/render"
	"github.com/Yashh56/atlas/internal/state"
)

func TestRenderProvider_Deploy(t *testing.T) {
	t.Setenv("RENDER_API_KEY", "mock-token")
	// Set up mock server
	var requestedTrigger bool
	var requestedStatus bool
	var requestedService bool

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mock-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		switch {
		case r.Method == "GET" && r.URL.Path == "/v1/owners":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`[{"owner": {"id": "usr-123"}}]`))

		case r.Method == "POST" && r.URL.Path == "/v1/services/srv-123/deploys":
			requestedTrigger = true
			var body map[string]string
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if body["commitId"] != "abcdef123" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusCreated)
			w.Write([]byte(`{"id": "dep-456"}`))

		case r.Method == "GET" && r.URL.Path == "/v1/services/srv-123/deploys/dep-456":
			requestedStatus = true
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			// Mocking that the deploy succeeded immediately
			w.Write([]byte(`{"status": "live"}`))

		case r.Method == "GET" && r.URL.Path == "/v1/services/srv-123":
			requestedService = true
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`{
				"serviceDetails": {
					"webServiceDetails": {
						"url": "https://myapp.onrender.com"
					}
				}
			}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	os.Setenv("RENDER_TOKEN", "mock-token")
	defer os.Unsetenv("RENDER_TOKEN")

	// Create a dummy workspace and project.json
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	os.MkdirAll(atlasDir, 0755)

	serviceID := "srv-123"
	sha := "abcdef123"
	proj := struct {
		RenderServiceID *string `json:"render_service_id"`
		Git             struct {
			CommitSHA *string `json:"commit_sha"`
		} `json:"git"`
	}{
		RenderServiceID: &serviceID,
	}
	proj.Git.CommitSHA = &sha
	state.SaveJSON(atlasDir, "project.json", &proj)

	provider := &render.RenderProvider{
		BaseURL:      srv.URL,
		TickInterval: 10 * time.Millisecond,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	in := deploy.DeployInput{
		WorkspaceRoot: wsRoot,
		SessionDir:    atlasDir,
		Environment:   "production",
	}
	dep, err := provider.Deploy(ctx, in)
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}

	if !requestedTrigger {
		t.Error("Expected trigger request")
	}
	if !requestedStatus {
		t.Error("Expected status request")
	}
	if !requestedService {
		t.Error("Expected service fetch request")
	}

	if dep == nil {
		t.Fatal("Expected deployment, got nil")
	}
	if dep.URL != "https://myapp.onrender.com" {
		t.Errorf("Expected URL %q, got %q", "https://myapp.onrender.com", dep.URL)
	}
	if dep.Provider != "render" {
		t.Errorf("Expected provider 'render', got %q", dep.Provider)
	}
	if dep.ServiceID != "srv-123" {
		t.Errorf("Expected ServiceID 'srv-123', got %q", dep.ServiceID)
	}
}

func TestRenderProvider_Logs(t *testing.T) {
	os.Setenv("RENDER_TOKEN", "mock-token")
	defer os.Unsetenv("RENDER_TOKEN")

	var logReqCount int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer mock-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}

		if r.URL.Path == "/v1/owners" {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			w.Write([]byte(`[{"owner": {"id": "usr-123"}}]`))
			return
		}

		if r.URL.Path == "/v1/logs" {
			logReqCount++
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusOK)
			if r.URL.Query().Get("startTime") == "" {
				w.Write([]byte(`{"logs": [{"message": "log line 1", "timestamp": "time1"}], "hasMore": true, "nextStartTime": "time1"}`))
			} else if r.URL.Query().Get("startTime") == "time1" {
				w.Write([]byte(`{"logs": [{"message": "log line 2", "timestamp": "time2"}], "hasMore": false, "nextStartTime": ""}`))
			} else {
				w.Write([]byte(`{"logs": [], "hasMore": false}`))
			}
			return
		}

		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	wsRoot := t.TempDir()
	os.MkdirAll(filepath.Join(wsRoot, ".atlas"), 0755)
	state.SaveJSON(filepath.Join(wsRoot, ".atlas"), "project.json", map[string]interface{}{
		"render_service_id": "srv-123",
	})

	p := &render.RenderProvider{
		BaseURL: srv.URL,
	}

	d := &deploy.Deployment{
		WorkspaceRoot: wsRoot,
	}

	var buf bytes.Buffer
	err := p.Logs(context.Background(), d, &buf, false)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	output := buf.String()
	if !bytes.Contains([]byte(output), []byte("log line 1")) || !bytes.Contains([]byte(output), []byte("log line 2")) {
		t.Errorf("expected logs not found in output: %s", output)
	}

	if logReqCount != 2 {
		t.Errorf("expected 2 log requests (pagination), got %d", logReqCount)
	}
}

func TestRenderProvider_Rollback_ServiceIDValidation(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := os.MkdirAll(atlasDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := state.SaveJSON(atlasDir, "project.json", map[string]string{
		"render_service_id": "srv-expected",
	}); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}

	p := &render.RenderProvider{}

	// Legacy record missing both ServiceID and URL
	err := p.Rollback(context.Background(), &deploy.Deployment{
		Provider:    "render",
		ProviderRef: "commit-1",
	}, deploy.DeployInput{
		WorkspaceRoot: wsRoot,
		SessionDir:    atlasDir,
		Token:         "tok",
	})
	if err == nil || !strings.Contains(err.Error(), "missing both ServiceID and URL") {
		t.Fatalf("expected missing ServiceID and URL error, got: %v", err)
	}

	// Legacy record with URL that does not match service details
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/services/srv-expected":
			_, _ = w.Write([]byte(`{"serviceDetails":{"url":"https://actual-app.onrender.com"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/services/srv-expected/deploys":
			_, _ = w.Write([]byte(`{"id":"dep-legacy-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/services/srv-expected/deploys/dep-legacy-1":
			_, _ = w.Write([]byte(`{"status":"live"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	pLegacy := &render.RenderProvider{
		BaseURL:      srv.URL,
		TickInterval: 5 * time.Millisecond,
	}
	err = pLegacy.Rollback(context.Background(), &deploy.Deployment{
		Provider:    "render",
		ProviderRef: "commit-1",
		URL:         "https://other-app.onrender.com",
	}, deploy.DeployInput{
		WorkspaceRoot: wsRoot,
		SessionDir:    atlasDir,
		Token:         "tok",
	})
	if err == nil || !strings.Contains(err.Error(), "could not be verified against service") {
		t.Fatalf("expected legacy URL verification error, got: %v", err)
	}

	// Legacy record with matching URL succeeds
	err = pLegacy.Rollback(context.Background(), &deploy.Deployment{
		Provider:    "render",
		ProviderRef: "commit-1",
		URL:         "https://actual-app.onrender.com/",
	}, deploy.DeployInput{
		WorkspaceRoot:  wsRoot,
		SessionDir:     atlasDir,
		Token:          "tok",
		ProgressWriter: io.Discard,
	})
	if err != nil {
		t.Fatalf("expected legacy record with matching URL to succeed, got: %v", err)
	}

	// Mismatched ServiceID
	err = p.Rollback(context.Background(), &deploy.Deployment{
		Provider:    "render",
		ProviderRef: "commit-1",
		ServiceID:   "srv-other",
	}, deploy.DeployInput{
		WorkspaceRoot: wsRoot,
		SessionDir:    atlasDir,
		Token:         "tok",
	})
	if err == nil || !strings.Contains(err.Error(), "does not match resolved service") {
		t.Fatalf("expected mismatched ServiceID error, got: %v", err)
	}
}

func TestRenderProvider_Rollback_SuccessAndProgressWriter(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := os.MkdirAll(atlasDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	if err := state.SaveJSON(atlasDir, "project.json", map[string]string{
		"render_service_id": "srv-123",
	}); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}

	statusCalls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/v1/services/srv-123/deploys":
			_, _ = w.Write([]byte(`{"id":"dep-rb-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/services/srv-123/deploys/dep-rb-1":
			statusCalls++
			if statusCalls == 1 {
				_, _ = w.Write([]byte(`{"status":"build_in_progress"}`))
				return
			}
			_, _ = w.Write([]byte(`{"status":"live"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p := &render.RenderProvider{
		BaseURL:      srv.URL,
		TickInterval: 5 * time.Millisecond,
	}

	oldStdout := os.Stdout
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = wPipe
	defer func() { os.Stdout = oldStdout }()

	rbErr := p.Rollback(context.Background(), &deploy.Deployment{
		Provider:    "render",
		ProviderRef: "commit-abc",
		ServiceID:   "srv-123",
	}, deploy.DeployInput{
		WorkspaceRoot:  wsRoot,
		SessionDir:     atlasDir,
		Token:          "tok",
		ProgressWriter: io.Discard,
	})

	_ = wPipe.Close()
	os.Stdout = oldStdout
	var stdoutBuf bytes.Buffer
	_, _ = stdoutBuf.ReadFrom(rPipe)
	_ = rPipe.Close()

	if rbErr != nil {
		t.Fatalf("Rollback failed: %v", rbErr)
	}
	if stdoutBuf.Len() != 0 {
		t.Errorf("expected nothing written to os.Stdout when ProgressWriter is io.Discard, got %q", stdoutBuf.String())
	}
}

func TestRenderProvider_Deploy_RejectsPreviewWithoutHTTP(t *testing.T) {
	hitServer := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitServer = true
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	p := &render.RenderProvider{BaseURL: srv.URL}
	_, err := p.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot: t.TempDir(),
		SessionDir:    t.TempDir(),
		Environment:   "preview",
		Token:         "mock-token",
	})
	if err == nil || !strings.Contains(err.Error(), "render does not support ad-hoc preview deployments via API; use --prod or Render PR previews") {
		t.Fatalf("expected render preview error, got: %v", err)
	}
	if hitServer {
		t.Error("expected Render preview error to return before hitting HTTP server")
	}
}

func TestRenderProvider_Deploy_ReprovisionWritesToProgressWriter(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/owners":
			_, _ = w.Write([]byte(`[{"owner": {"id": "usr-123"}}]`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/services/srv-stale":
			w.WriteHeader(http.StatusNotFound)
		case r.Method == http.MethodPost && r.URL.Path == "/v1/services":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"service": {"id": "srv-new"}}`))
		case r.Method == http.MethodPost && r.URL.Path == "/v1/services/srv-new/deploys":
			w.WriteHeader(http.StatusCreated)
			_, _ = w.Write([]byte(`{"id": "dep-1"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/services/srv-new/deploys/dep-1":
			_, _ = w.Write([]byte(`{"status": "live"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/v1/services/srv-new":
			_, _ = w.Write([]byte(`{"serviceDetails": {"url": "https://new.onrender.com"}}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	_ = os.MkdirAll(atlasDir, 0o755)
	_ = state.SaveJSON(atlasDir, "project.json", map[string]any{
		"render_service_id": "srv-stale",
		"framework":         "react",
		"package_manager":   "npm",
		"git": map[string]any{
			"commit_sha": "abc123",
			"branch":     "main",
			"remote":     "https://github.com/example/app.git",
		},
	})

	p := &render.RenderProvider{
		BaseURL:      srv.URL,
		TickInterval: 5 * time.Millisecond,
	}

	var progressBuf bytes.Buffer
	origStdout := os.Stdout
	rPipe, wPipe, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = wPipe

	dep, deployErr := p.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot:  wsRoot,
		SessionDir:     atlasDir,
		Environment:    "production",
		Token:          "mock-token",
		ProgressWriter: &progressBuf,
	})

	_ = wPipe.Close()
	os.Stdout = origStdout
	var stdoutBuf bytes.Buffer
	_, _ = stdoutBuf.ReadFrom(rPipe)
	_ = rPipe.Close()

	if deployErr != nil {
		t.Fatalf("Deploy failed: %v", deployErr)
	}
	if dep == nil || dep.ServiceID != "srv-new" {
		t.Fatalf("expected reprovisioned service srv-new, got %+v", dep)
	}
	if stdoutBuf.Len() != 0 {
		t.Errorf("expected nothing written to os.Stdout, got %q", stdoutBuf.String())
	}
	if !strings.Contains(progressBuf.String(), "Previous Render service not found, reprovisioning...") {
		t.Errorf("expected reprovision message in ProgressWriter, got %q", progressBuf.String())
	}
}

func TestRenderProvider_ListEnvKeys(t *testing.T) {
	var p deploy.Provider = &render.RenderProvider{}
	if _, ok := p.(deploy.Promoter); ok {
		t.Fatal("RenderProvider must not implement deploy.Promoter")
	}
	if _, ok := p.(deploy.PreviewLister); ok {
		t.Fatal("RenderProvider must not implement deploy.PreviewLister")
	}

	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	_ = os.MkdirAll(atlasDir, 0o755)
	_ = state.SaveJSON(atlasDir, "project.json", map[string]string{
		"render_service_id": "srv-env-1",
	})

	t.Run("returns sorted keys only", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer tok-render" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			if r.Method != http.MethodGet || r.URL.Path != "/v1/services/srv-env-1/env-vars" {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[
				{"envVar":{"key":"STRIPE_SECRET","value":"NEVER_RETURN_THIS"}},
				{"envVar":{"key":"API_KEY","value":"OR_THIS"}},
				{"envVar":{"key":"API_KEY","value":"DUPE"}}
			]`))
		}))
		defer srv.Close()

		rp := &render.RenderProvider{BaseURL: srv.URL}
		keys, err := rp.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: wsRoot,
			SessionDir:    atlasDir,
			Token:         "tok-render",
		})
		if err != nil {
			t.Fatalf("ListEnvKeys failed: %v", err)
		}
		if strings.Join(keys, ",") != "API_KEY,STRIPE_SECRET" {
			t.Errorf("keys = %v, want [API_KEY STRIPE_SECRET]", keys)
		}
	})

	t.Run("error does not leak response body", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"secret":"LEAKED_RENDER_BODY"}`))
		}))
		defer srv.Close()

		rp := &render.RenderProvider{BaseURL: srv.URL}
		_, err := rp.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: wsRoot,
			SessionDir:    atlasDir,
			Token:         "tok-render",
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if strings.Contains(err.Error(), "LEAKED_RENDER_BODY") {
			t.Fatalf("response body leaked in error message: %v", err)
		}
	})

	t.Run("paginates across cursor pages", func(t *testing.T) {
		var cursors []string
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Query().Get("limit") != "100" {
				t.Errorf("expected limit=100, got %q", r.URL.Query().Get("limit"))
			}
			cur := r.URL.Query().Get("cursor")
			cursors = append(cursors, cur)
			w.Header().Set("Content-Type", "application/json")
			if cur == "" {
				_, _ = w.Write([]byte(`[
					{"cursor":"c1","envVar":{"key":"Z_KEY","value":"v1"}},
					{"cursor":"c2","envVar":{"key":"A_KEY","value":"v2"}}
				]`))
				return
			}
			if cur == "c2" {
				_, _ = w.Write([]byte(`[
					{"envVar":{"key":"M_KEY","value":"v3"}},
					{"envVar":{"key":"A_KEY","value":"dup"}}
				]`))
				return
			}
			http.Error(w, "unexpected cursor", http.StatusBadRequest)
		}))
		defer srv.Close()

		rp := &render.RenderProvider{BaseURL: srv.URL}
		keys, err := rp.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: wsRoot,
			SessionDir:    atlasDir,
			Token:         "tok-render",
		})
		if err != nil {
			t.Fatalf("ListEnvKeys failed: %v", err)
		}
		if strings.Join(cursors, ",") != ",c2" {
			t.Errorf("cursors = %v, want [\"\" \"c2\"]", cursors)
		}
		if strings.Join(keys, ",") != "A_KEY,M_KEY,Z_KEY" {
			t.Errorf("keys = %v, want [A_KEY M_KEY Z_KEY]", keys)
		}
	})
}
