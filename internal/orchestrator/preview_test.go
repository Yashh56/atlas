package orchestrator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/config"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/deploy/render"
	"github.com/Yashh56/atlas/internal/workspace"
)

type fakePreviewDeleteProvider struct {
	name            string
	deleteErr       error
	deleteCalled    bool
	lastTarget      *deploy.Deployment
	lastDeployInput deploy.DeployInput
}

func (f *fakePreviewDeleteProvider) Name() string { return f.name }

func (f *fakePreviewDeleteProvider) Deploy(_ context.Context, _ deploy.DeployInput) (*deploy.Deployment, error) {
	return nil, errors.New("not implemented")
}

func (f *fakePreviewDeleteProvider) HealthCheck(_ context.Context, _ *deploy.Deployment) error {
	return nil
}

func (f *fakePreviewDeleteProvider) Rollback(_ context.Context, _ *deploy.Deployment, _ deploy.DeployInput) error {
	return nil
}

func (f *fakePreviewDeleteProvider) DeletePreview(_ context.Context, d *deploy.Deployment, in deploy.DeployInput) error {
	f.deleteCalled = true
	f.lastTarget = d
	f.lastDeployInput = in
	return f.deleteErr
}

type fakePreviewDeployProvider struct {
	name      string
	deployRes *deploy.Deployment
	deployErr error
	healthErr error
}

func (f *fakePreviewDeployProvider) Name() string { return f.name }

func (f *fakePreviewDeployProvider) Deploy(_ context.Context, _ deploy.DeployInput) (*deploy.Deployment, error) {
	return f.deployRes, f.deployErr
}

func (f *fakePreviewDeployProvider) HealthCheck(_ context.Context, _ *deploy.Deployment) error {
	return f.healthErr
}

func (f *fakePreviewDeployProvider) Rollback(_ context.Context, _ *deploy.Deployment, _ deploy.DeployInput) error {
	return nil
}

func TestLastPreview_CRUDAndRemoveDeletesEmptyFile(t *testing.T) {
	atlasDir := filepath.Join(t.TempDir(), ".atlas")

	got, err := ListLastPreview(atlasDir)
	if err != nil {
		t.Fatalf("expected nil error on missing file, got %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected empty map, got %v", got)
	}

	now := time.Now().UTC().Truncate(time.Second)
	v := &deploy.Deployment{
		URL:         "https://preview.vercel.app",
		Provider:    "vercel",
		ProviderRef: "https://preview.vercel.app",
		DeployedAt:  now,
	}
	n := &deploy.Deployment{
		URL:         "https://preview.netlify.app",
		Provider:    "netlify",
		ProviderRef: "dep_net_1",
		SiteID:      "site_1",
		DeployedAt:  now,
	}

	if err := SaveLastPreview(atlasDir, "vercel", v); err != nil {
		t.Fatalf("SaveLastPreview vercel: %v", err)
	}
	if err := SaveLastPreview(atlasDir, "netlify", n); err != nil {
		t.Fatalf("SaveLastPreview netlify: %v", err)
	}

	loaded, err := LoadLastPreview(atlasDir, "netlify")
	if err != nil {
		t.Fatalf("LoadLastPreview netlify: %v", err)
	}
	if loaded == nil || loaded.ProviderRef != "dep_net_1" {
		t.Fatalf("unexpected loaded netlify record: %+v", loaded)
	}

	if err := RemoveLastPreview(atlasDir, "vercel", v); err != nil {
		t.Fatalf("RemoveLastPreview vercel: %v", err)
	}
	all, err := ListLastPreview(atlasDir)
	if err != nil {
		t.Fatalf("ListLastPreview after first remove: %v", err)
	}
	if len(all) != 1 || all["netlify"] == nil {
		t.Fatalf("expected only netlify record left, got %+v", all)
	}

	if err := RemoveLastPreview(atlasDir, "netlify", n); err != nil {
		t.Fatalf("RemoveLastPreview netlify: %v", err)
	}
	if _, err := os.Stat(filepath.Join(atlasDir, lastPreviewFile)); !os.IsNotExist(err) {
		t.Fatalf("expected last_preview.json to be removed when empty, got stat err=%v", err)
	}
}

func TestDeletePreview_RequiresConfirmationNonInteractive(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := SaveLastPreview(atlasDir, "vercel", &deploy.Deployment{
		URL:         "https://prev.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_prev",
		DeployedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveLastPreview: %v", err)
	}

	fp := &fakePreviewDeleteProvider{name: "vercel"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	_, err := DeletePreview(context.Background(), wsRoot, PreviewDeleteOptions{
		Yes:           false,
		IsInteractive: false,
		Output:        &out,
		Registry:      reg,
	})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes error, got %v", err)
	}
	if fp.deleteCalled {
		t.Fatal("DeletePreview must not be called without confirmation")
	}
}

func TestDeletePreview_InteractiveNoAbortsAndYesDeletes(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := SaveLastPreview(atlasDir, "vercel", &deploy.Deployment{
		URL:         "https://prev.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_prev",
		DeployedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveLastPreview: %v", err)
	}

	fp := &fakePreviewDeleteProvider{name: "vercel"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	_, err := DeletePreview(context.Background(), wsRoot, PreviewDeleteOptions{
		IsInteractive: true,
		Input:         strings.NewReader("n\n"),
		Output:        &out,
		Registry:      reg,
	})
	if err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancelled error on 'n', got %v", err)
	}
	if fp.deleteCalled {
		t.Fatal("DeletePreview must not be called when user enters n")
	}

	out.Reset()
	summary, err := DeletePreview(context.Background(), wsRoot, PreviewDeleteOptions{
		IsInteractive: true,
		Input:         strings.NewReader("y\n"),
		Output:        &out,
		Registry:      reg,
	})
	if err != nil {
		t.Fatalf("DeletePreview with 'y' failed: %v", err)
	}
	if !fp.deleteCalled || !summary.Success {
		t.Fatalf("expected deleteCalled=true and Success=true, got called=%v summary=%+v", fp.deleteCalled, summary)
	}
	rem, err := ListLastPreview(atlasDir)
	if err != nil {
		t.Fatalf("ListLastPreview: %v", err)
	}
	if len(rem) != 0 {
		t.Fatalf("expected preview record removed, got %+v", rem)
	}
}

func TestDeletePreview_YesJSONEmitsSummary(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := SaveLastPreview(atlasDir, "vercel", &deploy.Deployment{
		URL:         "https://prev.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_prev",
		DeployedAt:  time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
	}); err != nil {
		t.Fatalf("SaveLastPreview: %v", err)
	}

	fp := &fakePreviewDeleteProvider{name: "vercel"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	summary, err := DeletePreview(context.Background(), wsRoot, PreviewDeleteOptions{
		Yes:      true,
		JSONMode: true,
		Output:   &out,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("DeletePreview failed: %v", err)
	}
	if fp.lastDeployInput.ProgressWriter != io.Discard {
		t.Errorf("expected ProgressWriter io.Discard in JSONMode, got %T", fp.lastDeployInput.ProgressWriter)
	}
	if !summary.Success || summary.Provider != "vercel" || summary.DeploymentURL != "https://prev.vercel.app" {
		t.Errorf("unexpected summary: %+v", summary)
	}

	var parsed PreviewDeleteSummary
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("expected valid JSON output, got error %v (raw: %s)", err, out.String())
	}
	if !parsed.Success || parsed.Provider != "vercel" {
		t.Errorf("unexpected parsed JSON: %+v", parsed)
	}
}

func TestDeletePreview_UnsupportedProviderReturnsError(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := SaveLastPreview(atlasDir, "render", &deploy.Deployment{
		URL:         "https://prev.onrender.com",
		Provider:    "render",
		ProviderRef: "srv_1",
	}); err != nil {
		t.Fatalf("SaveLastPreview: %v", err)
	}

	reg := deploy.NewRegistry()
	reg.Register(&render.RenderProvider{})

	var out bytes.Buffer
	_, err := DeletePreview(context.Background(), wsRoot, PreviewDeleteOptions{
		Provider: "render",
		Yes:      true,
		Output:   &out,
		Registry: reg,
	})
	if err == nil || !strings.Contains(err.Error(), "does not support deleting preview deployments") {
		t.Fatalf("expected unsupported error for render, got: %v", err)
	}
}

func TestDeletePreview_AtlasYAMLProviderPrecedence(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := os.WriteFile(filepath.Join(wsRoot, "atlas.yaml"), []byte("provider: netlify\n"), 0o644); err != nil {
		t.Fatalf("write atlas.yaml: %v", err)
	}
	_ = SaveLastPreview(atlasDir, "vercel", &deploy.Deployment{URL: "https://v.app", Provider: "vercel", ProviderRef: "v1"})
	_ = SaveLastPreview(atlasDir, "netlify", &deploy.Deployment{URL: "https://n.app", Provider: "netlify", ProviderRef: "n1"})

	fv := &fakePreviewDeleteProvider{name: "vercel"}
	fn := &fakePreviewDeleteProvider{name: "netlify"}
	reg := deploy.NewRegistry()
	reg.Register(fv)
	reg.Register(fn)

	var out bytes.Buffer
	summary, err := DeletePreview(context.Background(), wsRoot, PreviewDeleteOptions{
		Yes:      true,
		Output:   &out,
		Registry: reg,
	})
	if err != nil {
		t.Fatalf("DeletePreview failed: %v", err)
	}
	if !fn.deleteCalled || fv.deleteCalled {
		t.Fatalf("expected netlify to be chosen from atlas.yaml, got netlify=%v vercel=%v", fn.deleteCalled, fv.deleteCalled)
	}
	if summary.Provider != "netlify" {
		t.Errorf("expected provider netlify, got %q", summary.Provider)
	}
}

func TestExecuteDeploy_PreviewPersistsEvenWhenHealthCheckFails(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	sessDir := filepath.Join(atlasDir, "sessions", "sess_prev_hc")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatalf("mkdir sessDir: %v", err)
	}

	ws := &workspace.Workspace{
		Root:   wsRoot,
		Exists: true,
	}
	planner := NewPlanner("sess_prev_hc")
	dep := NewDeployment("vercel")
	dep.Environment = "preview"

	fp := &fakePreviewDeployProvider{
		name: "vercel",
		deployRes: &deploy.Deployment{
			URL:         "https://preview-unhealthy.vercel.app",
			Provider:    "vercel",
			ProviderRef: "https://preview-unhealthy.vercel.app",
			DeployedAt:  time.Now().UTC(),
		},
		healthErr: errors.New("status 503"),
	}

	err := executeDeploy(
		context.Background(),
		ws,
		sessDir,
		planner,
		&config.Config{},
		dep,
		fp,
		"vercel",
		RunOptions{
			NonInteractive: true,
			JSONMode:       true,
			Action:         ActionDeploy,
		},
	)
	if err == nil || !strings.Contains(err.Error(), "preview deployment health check failed") {
		t.Fatalf("expected preview health check failure error, got: %v", err)
	}

	prev, loadErr := LoadLastPreview(atlasDir, "vercel")
	if loadErr != nil {
		t.Fatalf("LoadLastPreview: %v", loadErr)
	}
	if prev == nil || prev.URL != "https://preview-unhealthy.vercel.app" {
		t.Fatalf("expected preview deployment persisted despite health check failure, got %+v", prev)
	}

	healthy, hErr := ListLastHealthy(atlasDir)
	if hErr != nil {
		t.Fatalf("ListLastHealthy: %v", hErr)
	}
	if len(healthy) != 0 {
		t.Fatalf("expected last_healthy.json untouched, got %+v", healthy)
	}
}

func TestRemoveLastPreview_DoesNotRemoveReplacedRecord(t *testing.T) {
	atlasDir := filepath.Join(t.TempDir(), ".atlas")
	t1 := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	t2 := t1.Add(time.Minute)

	previewA := &deploy.Deployment{
		URL:         "https://prev-a.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_a",
		Environment: "preview",
		DeployedAt:  t1,
	}
	previewB := &deploy.Deployment{
		URL:         "https://prev-b.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_b",
		Environment: "preview",
		DeployedAt:  t2,
	}

	if err := SaveLastPreview(atlasDir, "vercel", previewB); err != nil {
		t.Fatalf("SaveLastPreview previewB: %v", err)
	}
	if err := RemoveLastPreview(atlasDir, "vercel", previewA); err != nil {
		t.Fatalf("RemoveLastPreview previewA: %v", err)
	}

	loaded, err := LoadLastPreview(atlasDir, "vercel")
	if err != nil {
		t.Fatalf("LoadLastPreview: %v", err)
	}
	if loaded == nil || loaded.ProviderRef != "dpl_b" {
		t.Fatalf("expected previewB to remain intact, got %+v", loaded)
	}
}

func TestExecuteDeploy_PreviewPersistsPartialResultOnDeployError(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	sessDir := filepath.Join(atlasDir, "sessions", "sess_prev_partial")
	if err := os.MkdirAll(sessDir, 0o755); err != nil {
		t.Fatalf("mkdir sessDir: %v", err)
	}

	ws := &workspace.Workspace{
		Root:   wsRoot,
		Exists: true,
	}
	planner := NewPlanner("sess_prev_partial")
	dep := NewDeployment("railway")
	dep.Environment = "preview"

	fp := &fakePreviewDeployProvider{
		name: "railway",
		deployRes: &deploy.Deployment{
			URL:         "https://partial-prev.up.railway.app",
			Provider:    "railway",
			ProviderRef: "dep_partial_1",
			ProjectID:   "proj_1",
			ServiceID:   "svc_1",
			Environment: "preview",
			DeployedAt:  time.Now().UTC(),
		},
		deployErr: errors.New("readiness failed: CRASHED"),
	}

	err := executeDeploy(
		context.Background(),
		ws,
		sessDir,
		planner,
		&config.Config{},
		dep,
		fp,
		"railway",
		RunOptions{
			NonInteractive: true,
			JSONMode:       true,
			Action:         ActionDeploy,
		},
	)
	if err == nil || !strings.Contains(err.Error(), "deployment failed:") {
		t.Fatalf("expected deployment failed error, got: %v", err)
	}

	prev, loadErr := LoadLastPreview(atlasDir, "railway")
	if loadErr != nil {
		t.Fatalf("LoadLastPreview: %v", loadErr)
	}
	if prev == nil || prev.ProviderRef != "dep_partial_1" || prev.ProjectID != "proj_1" || prev.Environment != "preview" {
		t.Fatalf("expected partial preview deployment persisted, got %+v", prev)
	}
}
