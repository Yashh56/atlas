package orchestrator

import (
	"bytes"
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/deploy"
)

type fakePromoteProvider struct {
	fakeRollbackProvider
	promoteErr    error
	promoteCalled bool
	promotedDep   *deploy.Deployment
	promoteResult *deploy.Deployment
}

func (f *fakePromoteProvider) Promote(_ context.Context, d *deploy.Deployment, in deploy.DeployInput) (*deploy.Deployment, error) {
	f.promoteCalled = true
	f.promotedDep = d
	f.lastDeployInput = in
	if f.promoteErr != nil {
		return nil, f.promoteErr
	}
	return f.promoteResult, nil
}

func TestPromote_ConfirmationGuard(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	_ = AppendHistory(atlasDir, HistoryEntry{
		ID:          "dep_prev1",
		Provider:    "vercel",
		Environment: "preview",
		URL:         "https://prev.vercel.app",
		ProviderRef: "dpl_prev1",
		Healthy:     true,
		DeployedAt:  time.Now().UTC(),
	})

	fp := &fakePromoteProvider{fakeRollbackProvider: fakeRollbackProvider{name: "vercel"}}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	var out bytes.Buffer
	_, err := Promote(context.Background(), wsRoot, PromoteOptions{
		To:            "dep_prev1",
		Yes:           false,
		IsInteractive: false,
		Output:        &out,
		Registry:      reg,
	})
	if err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("expected --yes error, got: %v", err)
	}
	if fp.promoteCalled {
		t.Fatal("Promote must not run without confirmation")
	}
}

func TestPromote_RejectsNonPreviewEntry(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	_ = AppendHistory(atlasDir, HistoryEntry{
		ID:          "dep_prod1",
		Provider:    "vercel",
		Environment: "production",
		URL:         "https://prod.vercel.app",
		ProviderRef: "dpl_prod1",
		Healthy:     true,
	})

	fp := &fakePromoteProvider{fakeRollbackProvider: fakeRollbackProvider{name: "vercel"}}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	_, err := Promote(context.Background(), wsRoot, PromoteOptions{
		To:       "dep_prod1",
		Yes:      true,
		Output:   &bytes.Buffer{},
		Registry: reg,
	})
	if err == nil || !strings.Contains(err.Error(), "not preview") {
		t.Fatalf("expected non-preview rejection, got: %v", err)
	}
	if fp.promoteCalled {
		t.Fatal("Promote must not run on production entry")
	}
}

func TestPromote_RejectsUnsupportedProviderAndMismatch(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	_ = AppendHistory(atlasDir, HistoryEntry{
		ID:          "dep_rw1",
		Provider:    "railway",
		Environment: "preview",
		URL:         "https://rw.up.railway.app",
		ProviderRef: "sha1",
		Healthy:     true,
	})

	// fakeRollbackProvider does NOT implement deploy.Promoter.
	fp := &fakeRollbackProvider{name: "railway"}
	reg := deploy.NewRegistry()
	reg.Register(fp)

	_, err := Promote(context.Background(), wsRoot, PromoteOptions{
		To:       "dep_rw1",
		Yes:      true,
		Output:   &bytes.Buffer{},
		Registry: reg,
	})
	if err == nil || !strings.Contains(err.Error(), "does not support promoting") {
		t.Fatalf("expected unsupported provider error, got: %v", err)
	}

	_, err = Promote(context.Background(), wsRoot, PromoteOptions{
		To:       "dep_rw1",
		Provider: "vercel",
		Yes:      true,
		Output:   &bytes.Buffer{},
		Registry: reg,
	})
	if err == nil || !strings.Contains(err.Error(), "belongs to provider") {
		t.Fatalf("expected provider mismatch error, got: %v", err)
	}
}

func TestPromote_HealthyAndUnhealthyHistoryUpdates(t *testing.T) {
	t.Run("healthy promote saves last_healthy and appends production history", func(t *testing.T) {
		wsRoot := t.TempDir()
		atlasDir := filepath.Join(wsRoot, ".atlas")
		_ = AppendHistory(atlasDir, HistoryEntry{
			ID:          "dep_prev_ok",
			Provider:    "vercel",
			Environment: "preview",
			CommitSHA:   "abc123def456",
			URL:         "https://prev-ok.vercel.app",
			ProviderRef: "dpl_ok",
			Healthy:     true,
			DeployedAt:  time.Now().UTC().Add(-time.Hour),
		})

		fp := &fakePromoteProvider{
			fakeRollbackProvider: fakeRollbackProvider{name: "vercel"},
			promoteResult: &deploy.Deployment{
				URL:         "https://prod-new.vercel.app",
				Provider:    "vercel",
				ProviderRef: "dpl_prod_new",
				Environment: "production",
			},
		}
		reg := deploy.NewRegistry()
		reg.Register(fp)

		summary, err := Promote(context.Background(), wsRoot, PromoteOptions{
			To:       "dep_prev_ok",
			Yes:      true,
			JSONMode: true,
			Output:   &bytes.Buffer{},
			Registry: reg,
		})
		if err != nil {
			t.Fatalf("Promote failed: %v", err)
		}
		if !fp.promoteCalled || !fp.healthCalled {
			t.Fatalf("expected Promote and HealthCheck to be called")
		}
		if !summary.Success || summary.Provider != "vercel" || summary.DeploymentURL != "https://prod-new.vercel.app" || summary.ProviderRef != "dpl_prod_new" {
			t.Fatalf("unexpected summary: %+v", summary)
		}
		if fp.lastHealthTarget == nil || fp.lastHealthTarget.URL != "https://prod-new.vercel.app" {
			t.Fatalf("expected health check on promoted URL https://prod-new.vercel.app, got %+v", fp.lastHealthTarget)
		}

		lastHealthy, err := LoadLastHealthy(atlasDir, "vercel")
		if err != nil || lastHealthy == nil || lastHealthy.ProviderRef != "dpl_prod_new" || lastHealthy.URL != "https://prod-new.vercel.app" {
			t.Fatalf("expected last_healthy.json updated with promoted deployment, got %+v err=%v", lastHealthy, err)
		}

		entries, err := LoadHistory(atlasDir)
		if err != nil || len(entries) != 2 {
			t.Fatalf("expected 2 history entries, got %d err=%v", len(entries), err)
		}
		if entries[0].Environment != "production" || !entries[0].Healthy || entries[0].CommitSHA != "abc123def456" || entries[0].URL != "https://prod-new.vercel.app" {
			t.Errorf("unexpected newest history entry: %+v", entries[0])
		}
	})

	t.Run("unhealthy promote appends production entry with Healthy false", func(t *testing.T) {
		wsRoot := t.TempDir()
		atlasDir := filepath.Join(wsRoot, ".atlas")
		_ = AppendHistory(atlasDir, HistoryEntry{
			ID:          "dep_prev_bad",
			Provider:    "vercel",
			Environment: "preview",
			URL:         "https://prev-bad.vercel.app",
			ProviderRef: "dpl_bad",
			Healthy:     true,
		})

		fp := &fakePromoteProvider{
			fakeRollbackProvider: fakeRollbackProvider{
				name:      "vercel",
				healthErr: errors.New("500 internal error"),
			},
		}
		reg := deploy.NewRegistry()
		reg.Register(fp)

		_, err := Promote(context.Background(), wsRoot, PromoteOptions{
			To:       "dep_prev_bad",
			Yes:      true,
			Output:   &bytes.Buffer{},
			Registry: reg,
		})
		if err == nil || !strings.Contains(err.Error(), "health check") {
			t.Fatalf("expected health check failure, got: %v", err)
		}

		entries, err := LoadHistory(atlasDir)
		if err != nil || len(entries) != 2 {
			t.Fatalf("expected 2 history entries, got %d err=%v", len(entries), err)
		}
		if entries[0].Environment != "production" || entries[0].Healthy {
			t.Errorf("expected unhealthy production entry, got: %+v", entries[0])
		}
	})
}
