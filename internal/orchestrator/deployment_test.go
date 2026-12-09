package orchestrator

import (
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/deploy"
)

func TestLoadLastHealthy_MissingFile(t *testing.T) {
	atlasDir := t.TempDir()

	got, err := LoadLastHealthy(atlasDir, "railway")
	if err != nil {
		t.Fatalf("expected nil error on missing file, got: %v", err)
	}
	if got != nil {
		t.Fatalf("expected nil deployment on missing file, got: %+v", got)
	}
}

func TestSaveAndLoadLastHealthy_RoundTrip(t *testing.T) {
	atlasDir := t.TempDir()

	railwayDep := &deploy.Deployment{
		URL:           "https://app.up.railway.app",
		Provider:      "railway",
		ProviderRef:   "abc1234",
		DeployedAt:    time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC),
		WorkspaceRoot: "/tmp/ws",
	}
	renderDep := &deploy.Deployment{
		URL:           "https://app.onrender.com",
		Provider:      "render",
		ProviderRef:   "dep_123",
		DeployedAt:    time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC),
		WorkspaceRoot: "/tmp/ws",
	}

	if err := SaveLastHealthy(atlasDir, "railway", railwayDep); err != nil {
		t.Fatalf("SaveLastHealthy(railway): %v", err)
	}
	if err := SaveLastHealthy(atlasDir, "render", renderDep); err != nil {
		t.Fatalf("SaveLastHealthy(render): %v", err)
	}

	gotRailway, err := LoadLastHealthy(atlasDir, "railway")
	if err != nil {
		t.Fatalf("LoadLastHealthy(railway): %v", err)
	}
	if gotRailway == nil || gotRailway.URL != railwayDep.URL || gotRailway.ProviderRef != "abc1234" {
		t.Fatalf("unexpected railway deployment: %+v", gotRailway)
	}

	gotRender, err := LoadLastHealthy(atlasDir, "render")
	if err != nil {
		t.Fatalf("LoadLastHealthy(render): %v", err)
	}
	if gotRender == nil || gotRender.URL != renderDep.URL || gotRender.ProviderRef != "dep_123" {
		t.Fatalf("unexpected render deployment: %+v", gotRender)
	}

	gotMissingProvider, err := LoadLastHealthy(atlasDir, "vercel")
	if err != nil {
		t.Fatalf("LoadLastHealthy(vercel): %v", err)
	}
	if gotMissingProvider != nil {
		t.Fatalf("expected nil for unrecorded provider, got: %+v", gotMissingProvider)
	}
}

func TestSaveLastHealthy_ConcurrentProvidersPreserved(t *testing.T) {
	atlasDir := t.TempDir()
	providers := []string{"railway", "render", "netlify", "vercel"}

	var wg sync.WaitGroup
	errs := make(chan error, len(providers))
	for _, p := range providers {
		p := p
		wg.Add(1)
		go func() {
			defer wg.Done()
			dep := &deploy.Deployment{
				URL:           fmt.Sprintf("https://%s.example.com", p),
				Provider:      p,
				ProviderRef:   "ref-" + p,
				DeployedAt:    time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC),
				WorkspaceRoot: "/tmp/ws",
			}
			if err := SaveLastHealthy(atlasDir, p, dep); err != nil {
				errs <- fmt.Errorf("SaveLastHealthy(%s): %w", p, err)
			}
		}()
	}
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatal(err)
	}

	for _, p := range providers {
		got, err := LoadLastHealthy(atlasDir, p)
		if err != nil {
			t.Fatalf("LoadLastHealthy(%s): %v", p, err)
		}
		if got == nil || got.ProviderRef != "ref-"+p {
			t.Fatalf("expected provider %s to be preserved, got: %+v", p, got)
		}
	}
}

func TestSaveLastHealthy_RecoversStaleLock(t *testing.T) {
	atlasDir := t.TempDir()
	lockPath := filepath.Join(atlasDir, "last_healthy.json.lock")
	if err := os.WriteFile(lockPath, []byte{}, 0o600); err != nil {
		t.Fatalf("failed to create stale lockfile: %v", err)
	}
	staleTime := time.Now().Add(-30 * time.Second)
	if err := os.Chtimes(lockPath, staleTime, staleTime); err != nil {
		t.Fatalf("failed to backdate lockfile mtime: %v", err)
	}

	dep := &deploy.Deployment{
		URL:           "https://app.up.railway.app",
		Provider:      "railway",
		ProviderRef:   "stale123",
		DeployedAt:    time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC),
		WorkspaceRoot: "/tmp/ws",
	}
	if err := SaveLastHealthy(atlasDir, "railway", dep); err != nil {
		t.Fatalf("expected SaveLastHealthy to recover from stale lock, got: %v", err)
	}

	got, err := LoadLastHealthy(atlasDir, "railway")
	if err != nil {
		t.Fatalf("LoadLastHealthy: %v", err)
	}
	if got == nil || got.ProviderRef != "stale123" {
		t.Fatalf("expected saved deployment after stale lock recovery, got: %+v", got)
	}
}
