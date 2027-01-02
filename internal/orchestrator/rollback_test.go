package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/deploy/netlify"
	"github.com/Yashh56/atlas/internal/deploy/render"
	"github.com/Yashh56/atlas/internal/state"
)

type fakeRollbackProvider struct {
	name             string
	rollbackErr      error
	healthErr        error
	rollbackCalled   bool
	healthCalled     bool
	lastTarget       *deploy.Deployment
	lastHealthTarget *deploy.Deployment
	lastDeployInput  deploy.DeployInput
}

func (f *fakeRollbackProvider) Name() string { return f.name }

func (f *fakeRollbackProvider) Deploy(_ context.Context, _ deploy.DeployInput) (*deploy.Deployment, error) {
	return nil, errors.New("not implemented")
}

func (f *fakeRollbackProvider) HealthCheck(_ context.Context, d *deploy.Deployment) error {
	f.healthCalled = true
	f.lastHealthTarget = d
	return f.healthErr
}

func (f *fakeRollbackProvider) Rollback(_ context.Context, to *deploy.Deployment, in deploy.DeployInput) error {
	f.rollbackCalled = true
	f.lastTarget = to
	f.lastDeployInput = in
	return f.rollbackErr
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestListLastHealthy_MissingAndRoundTrip(t *testing.T) {
	atlasDir := filepath.Join(t.TempDir(), ".atlas")

	got, err := ListLastHealthy(atlasDir)
	if err != nil {
		t.Fatalf("expected nil error on missing file, got %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty map, got %v", got)
	}

	now := time.Now().UTC().Truncate(time.Second)
	want := &deploy.Deployment{
		URL:         "https://example.netlify.app",
		Provider:    "netlify",
		ProviderRef: "dep_123",
		SiteID:      "site_abc",
		DeployedAt:  now,
	}
	if err := SaveLastHealthy(atlasDir, "netlify", want); err != nil {
		t.Fatalf("SaveLastHealthy failed: %v", err)
	}

	got, err = ListLastHealthy(atlasDir)
	if err != nil {
		t.Fatalf("ListLastHealthy failed: %v", err)
	}
	if len(got) != 1 || got["netlify"] == nil {
		t.Fatalf("expected 1 netlify entry, got %+v", got)
	}
	if got["netlify"].URL != want.URL || got["netlify"].ProviderRef != want.ProviderRef || got["netlify"].SiteID != want.SiteID {
		t.Fatalf("round-trip mismatch: got %+v, want %+v", got["netlify"], want)
	}
}

func TestRollback_RefusesNonInteractiveWithoutYes(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := SaveLastHealthy(atlasDir, "vercel", &deploy.Deployment{
		URL:         "https://app.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_1",
		DeployedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveLastHealthy: %v", err)
	}

	fp := &fakeRollbackProvider{name: "vercel"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	_, err := Rollback(context.Background(), wsRoot, RollbackOptions{
		Yes:           false,
		IsInteractive: false,
		Output:        &out,
		Registry:      reg,
	})
	if err == nil {
		t.Fatal("expected error when non-interactive without --yes, got nil")
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes guidance in error, got: %v", err)
	}
	if fp.rollbackCalled {
		t.Fatal("provider.Rollback must not be called without confirmation")
	}
}

func TestRollback_SucceedsWithYes(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	sessID := "sess_test123"
	sessDir := filepath.Join(atlasDir, "sessions", sessID)
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatalf("mkdir sessDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(atlasDir, "sessions", "latest"), []byte(sessID+"\n"), 0o644); err != nil {
		t.Fatalf("write latest: %v", err)
	}

	deployedAt := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)
	if err := SaveLastHealthy(atlasDir, "vercel", &deploy.Deployment{
		URL:         "https://app.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_good",
		DeployedAt:  deployedAt,
	}); err != nil {
		t.Fatalf("SaveLastHealthy: %v", err)
	}

	fp := &fakeRollbackProvider{name: "vercel"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	summary, err := Rollback(context.Background(), wsRoot, RollbackOptions{
		Yes:      true,
		JSONMode: true,
		Output:   &out,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("Rollback failed: %v", err)
	}
	if !fp.rollbackCalled || !fp.healthCalled {
		t.Fatalf("expected Rollback and HealthCheck to be called, got rollback=%v health=%v", fp.rollbackCalled, fp.healthCalled)
	}
	if fp.lastDeployInput.SessionDir != sessDir {
		t.Errorf("expected SessionDir %q, got %q", sessDir, fp.lastDeployInput.SessionDir)
	}
	if fp.lastDeployInput.ProgressWriter != io.Discard {
		t.Errorf("expected ProgressWriter io.Discard in JSONMode, got %T", fp.lastDeployInput.ProgressWriter)
	}
	if !summary.Success || summary.Provider != "vercel" || summary.DeploymentURL != "https://app.vercel.app" || summary.ProviderRef != "dpl_good" {
		t.Errorf("unexpected summary: %+v", summary)
	}

	var parsed RollbackSummary
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("expected valid JSON output, got error %v (raw: %s)", err, out.String())
	}
	if !parsed.Success || parsed.Provider != "vercel" {
		t.Errorf("unexpected parsed JSON summary: %+v", parsed)
	}
}

func TestRollback_NoHealthyAndUnknownProvider(t *testing.T) {
	wsRoot := t.TempDir()
	var out bytes.Buffer

	_, err := Rollback(context.Background(), wsRoot, RollbackOptions{
		Yes:    true,
		Output: &out,
	})
	if err == nil || !strings.Contains(err.Error(), "no healthy deployments recorded") {
		t.Fatalf("expected no healthy deployments error, got: %v", err)
	}

	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := SaveLastHealthy(atlasDir, "vercel", &deploy.Deployment{
		URL:         "https://app.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_1",
	}); err != nil {
		t.Fatalf("SaveLastHealthy: %v", err)
	}

	_, err = Rollback(context.Background(), wsRoot, RollbackOptions{
		Provider: "render",
		Yes:      true,
		Output:   &out,
	})
	if err == nil || !strings.Contains(err.Error(), "no healthy deployment recorded for provider") {
		t.Fatalf("expected missing provider error, got: %v", err)
	}
}

func TestRollback_MultipleProvidersRequiresFlag(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	_ = SaveLastHealthy(atlasDir, "vercel", &deploy.Deployment{URL: "https://v.app", Provider: "vercel", ProviderRef: "v1"})
	_ = SaveLastHealthy(atlasDir, "netlify", &deploy.Deployment{URL: "https://n.app", Provider: "netlify", ProviderRef: "n1"})

	var out bytes.Buffer
	_, err := Rollback(context.Background(), wsRoot, RollbackOptions{
		Yes:    true,
		Output: &out,
	})
	if err == nil || !strings.Contains(err.Error(), "--provider") {
		t.Fatalf("expected --provider prompt error, got: %v", err)
	}
}

func TestNetlifyProvider_Rollback_FallbackToWorkspaceProjectJSON(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	prunedSessDir := filepath.Join(atlasDir, "sessions", "sess_pruned")

	if err := state.SaveJSON(atlasDir, "project.json", map[string]string{
		"netlify_site_id": "site_fallback_123",
	}); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}

	var requestedURL string
	origTransport := http.DefaultClient.Transport
	http.DefaultClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
		requestedURL = req.URL.String()
		return &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(`{}`)),
			Header:     make(http.Header),
		}, nil
	})
	defer func() { http.DefaultClient.Transport = origTransport }()

	p := &netlify.NetlifyProvider{}
	err := p.Rollback(context.Background(), &deploy.Deployment{
		Provider:    "netlify",
		ProviderRef: "dep_prev_1",
		SiteID:      "site_fallback_123",
	}, deploy.DeployInput{
		WorkspaceRoot: wsRoot,
		SessionDir:    prunedSessDir,
		Token:         "tok_test",
	})
	if err != nil {
		t.Fatalf("NetlifyProvider.Rollback failed: %v", err)
	}
	wantURL := "https://api.netlify.com/api/v1/sites/site_fallback_123/deploys/dep_prev_1/restore"
	if requestedURL != wantURL {
		t.Errorf("expected request URL %q, got %q", wantURL, requestedURL)
	}
}

func TestRenderProvider_Rollback_FallbackToWorkspaceProjectJSON(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	prunedSessDir := filepath.Join(atlasDir, "sessions", "sess_pruned")

	if err := state.SaveJSON(atlasDir, "project.json", map[string]string{
		"render_service_id": "srv_fallback_456",
	}); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}

	var triggeredPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method == http.MethodPost && r.URL.Path == "/v1/services/srv_fallback_456/deploys" {
			triggeredPath = r.URL.Path
			_, _ = w.Write([]byte(`{"id":"dep_r_1"}`))
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/v1/services/srv_fallback_456/deploys/dep_r_1" {
			_, _ = w.Write([]byte(`{"status":"live"}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	p := &render.RenderProvider{
		BaseURL:      srv.URL,
		TickInterval: 5 * time.Millisecond,
	}
	err := p.Rollback(context.Background(), &deploy.Deployment{
		Provider:    "render",
		ProviderRef: "commit_abc",
		ServiceID:   "srv_fallback_456",
	}, deploy.DeployInput{
		WorkspaceRoot: wsRoot,
		SessionDir:    prunedSessDir,
		Token:         "rnd_tok",
	})
	if err != nil {
		t.Fatalf("RenderProvider.Rollback failed: %v", err)
	}
	if triggeredPath != "/v1/services/srv_fallback_456/deploys" {
		t.Errorf("expected trigger path /v1/services/srv_fallback_456/deploys, got %q", triggeredPath)
	}
}

func TestRollback_WithTo_TargetsOlderEntryAndChecksProvider(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")

	olderTime := time.Date(2026, 12, 10, 8, 0, 0, 0, time.UTC)
	newerTime := time.Date(2026, 12, 15, 8, 0, 0, 0, time.UTC)

	if err := AppendHistory(atlasDir, HistoryEntry{
		ID:          "dep_old11111",
		Provider:    "vercel",
		Environment: "production",
		CommitSHA:   "1111aaaabbbb",
		URL:         "https://old.vercel.app",
		ProviderRef: "dpl_old",
		Healthy:     true,
		DeployedAt:  olderTime,
	}); err != nil {
		t.Fatalf("AppendHistory older: %v", err)
	}
	if err := AppendHistory(atlasDir, HistoryEntry{
		ID:          "dep_new22222",
		Provider:    "vercel",
		Environment: "production",
		CommitSHA:   "2222ccccdddd",
		URL:         "https://new.vercel.app",
		ProviderRef: "dpl_new",
		Healthy:     false,
		DeployedAt:  newerTime,
	}); err != nil {
		t.Fatalf("AppendHistory newer: %v", err)
	}

	fp := &fakeRollbackProvider{name: "vercel"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	// Reject mismatched provider.
	_, err := Rollback(context.Background(), wsRoot, RollbackOptions{
		Provider: "netlify",
		To:       "dep_old11111",
		Yes:      true,
		Output:   &out,
		Registry: reg,
	})
	if err == nil || !strings.Contains(err.Error(), "belongs to provider") {
		t.Fatalf("expected provider mismatch error, got: %v", err)
	}
	if fp.rollbackCalled {
		t.Fatal("provider.Rollback must not be called on provider mismatch")
	}

	// Succeed when provider is derived from history entry.
	out.Reset()
	summary, err := Rollback(context.Background(), wsRoot, RollbackOptions{
		To:       "dep_old11111",
		Yes:      true,
		JSONMode: true,
		Output:   &out,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("Rollback --to failed: %v", err)
	}
	if !fp.rollbackCalled || !fp.healthCalled {
		t.Fatalf("expected Rollback and HealthCheck to be called, got rollback=%v health=%v", fp.rollbackCalled, fp.healthCalled)
	}
	if fp.lastTarget == nil || fp.lastTarget.ProviderRef != "dpl_old" || fp.lastTarget.URL != "https://old.vercel.app" {
		t.Fatalf("unexpected rollback target: %+v", fp.lastTarget)
	}
	if !summary.Success || summary.Provider != "vercel" || summary.ProviderRef != "dpl_old" {
		t.Fatalf("unexpected summary: %+v", summary)
	}

	lastHealthy, err := LoadLastHealthy(atlasDir, "vercel")
	if err != nil || lastHealthy == nil || lastHealthy.ProviderRef != "dpl_old" || lastHealthy.URL != "https://old.vercel.app" {
		t.Fatalf("expected last_healthy.json updated to rolled-back target dpl_old, got %+v err=%v", lastHealthy, err)
	}
}

func TestRollback_WithTo_RejectsPreviewDeployment(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")

	if err := AppendHistory(atlasDir, HistoryEntry{
		ID:          "dep_prev9999",
		Provider:    "vercel",
		Environment: "preview",
		URL:         "https://prev.vercel.app",
		ProviderRef: "dpl_prev",
		Healthy:     true,
		DeployedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("AppendHistory preview: %v", err)
	}

	fp := &fakeRollbackProvider{name: "vercel"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	_, err := Rollback(context.Background(), wsRoot, RollbackOptions{
		To:       "dep_prev9999",
		Yes:      true,
		Output:   &out,
		Registry: reg,
	})
	if err == nil {
		t.Fatal("expected error when rolling back to a preview deployment, got nil")
	}
	if !strings.Contains(err.Error(), "atlas promote dep_prev9999") {
		t.Fatalf("expected error directing user to atlas promote, got: %v", err)
	}
	if fp.rollbackCalled {
		t.Fatal("provider.Rollback must not be called for a preview deployment")
	}
}
