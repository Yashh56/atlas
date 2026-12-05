package tools_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yashh56/atlas/internal/session"
	"github.com/Yashh56/atlas/internal/tools"
)

func TestCheckDjango_Incomplete(t *testing.T) {
	wsRoot, _ := filepath.Abs("../../fixtures/django-incomplete")
	// Must be a Render deploy for the full checklist to apply.
	chk := tools.CheckDjango{WorkspaceRoot: wsRoot, IsDeploy: true, ProviderName: "render"}
	sess := session.New(wsRoot)

	res, err := chk.Execute(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Success {
		t.Fatalf("expected check to fail, but it succeeded")
	}

	// Verify the specific failures that remain — note the DB message is now
	// the SQLite-ephemeral-disk message (not "dj_database_url not found").
	failures := []string{
		"Missing required packages in requirements.txt",
		"gunicorn (or uvicorn), whitenoise, dj-database-url",
		"WhiteNoiseMiddleware not found",
		"still using SQLite",
		"SECRET_KEY must be read from environment variables",
		"ALLOWED_HOSTS does not seem to include RENDER_EXTERNAL_HOSTNAME",
		"build.sh not found",
	}

	for _, f := range failures {
		if !strings.Contains(res.Error, f) {
			t.Errorf("expected error to contain %q, got: %s", f, res.Error)
		}
	}
}

// TestCheckDjango_NoDBApps verifies that a Django project with no DB-requiring
// apps in INSTALLED_APPS does NOT trigger the SQLite/Postgres failure.
func TestCheckDjango_NoDBApps(t *testing.T) {
	wsRoot, _ := filepath.Abs("../../fixtures/django-no-db")
	chk := tools.CheckDjango{WorkspaceRoot: wsRoot, IsDeploy: true, ProviderName: "render"}
	sess := session.New(wsRoot)

	res, err := chk.Execute(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	// It will fail on other checks (no requirements.txt, etc.) but must NOT
	// contain the SQLite message.
	if strings.Contains(res.Error, "still using SQLite") {
		t.Errorf("DB check should be skipped for projects with no DB-requiring apps, got: %s", res.Error)
	}
}

// TestCheckDjango_DebugHardcoded verifies that a hardcoded DEBUG=True triggers a failure.
func TestCheckDjango_DebugHardcoded(t *testing.T) {
	wsRoot, _ := filepath.Abs("../../fixtures/django-debug-true")
	chk := tools.CheckDjango{WorkspaceRoot: wsRoot, IsDeploy: true, ProviderName: "render"}
	sess := session.New(wsRoot)

	res, err := chk.Execute(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if res.Success {
		t.Fatalf("expected check to fail due to hardcoded DEBUG, but succeeded")
	}
	if !strings.Contains(res.Error, "DEBUG is hardcoded") {
		t.Errorf("expected error to contain 'DEBUG is hardcoded', got: %s", res.Error)
	}
}

func TestCheckDjango_Ready(t *testing.T) {
	wsRoot, _ := filepath.Abs("../../fixtures/django-ready")
	chk := tools.CheckDjango{WorkspaceRoot: wsRoot, IsDeploy: true, ProviderName: "render"}
	sess := session.New(wsRoot)

	res, err := chk.Execute(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if !res.Success {
		t.Errorf("Expected ready project to pass, but got failures:\n%s", res.Error)
	}
}

func TestCheckDjango_NoRoot(t *testing.T) {
	wsRoot, _ := filepath.Abs("../../fixtures/django-no-root")
	chk := tools.CheckDjango{WorkspaceRoot: wsRoot, IsDeploy: true, ProviderName: "render"}
	sess := session.New(wsRoot)

	res, err := chk.Execute(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Success {
		t.Error("Expected failure for missing root URL pattern, but it passed")
	} else if !strings.Contains(res.Error, "No root URL pattern found") {
		t.Errorf("Expected 'No root URL pattern found' error, got:\n%s", res.Error)
	}
}

func TestCheckDjango_MissingUrls(t *testing.T) {
	wsRoot, _ := filepath.Abs("../../fixtures/django-missing-urls")
	chk := tools.CheckDjango{WorkspaceRoot: wsRoot, IsDeploy: true, ProviderName: "render"}
	sess := session.New(wsRoot)

	res, err := chk.Execute(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Success {
		t.Error("Expected failure for missing urls.py, but it passed")
	} else if !strings.Contains(res.Error, "urls.py not found next to settings.py") {
		t.Errorf("Expected 'urls.py not found' error, got:\n%s", res.Error)
	}
}

func TestCheckDjango_Vercel(t *testing.T) {
	wsRoot, _ := filepath.Abs("../../fixtures/django-incomplete")
	chk := tools.CheckDjango{WorkspaceRoot: wsRoot, IsDeploy: true, ProviderName: "vercel"}
	sess := session.New(wsRoot)

	res, err := chk.Execute(context.Background(), sess)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}

	if res.Success {
		t.Fatalf("expected check to fail, but it succeeded")
	}

	failures := []string{
		"still using SQLite. Vercel's disks are ephemeral",
		"DEBUG = os.environ.get('VERCEL') is None",
		"ALLOWED_HOSTS does not seem to include VERCEL_URL",
		"STATIC_ROOT is not configured",
	}

	for _, f := range failures {
		if !strings.Contains(res.Error, f) {
			t.Errorf("expected error to contain %q, got: %s", f, res.Error)
		}
	}

	// Vercel should NOT require WhiteNoise or build.sh
	if strings.Contains(res.Error, "WhiteNoiseMiddleware not found") {
		t.Errorf("expected Vercel check to SKIP WhiteNoise requirement, but got it")
	}
	if strings.Contains(res.Error, "build.sh not found") {
		t.Errorf("expected Vercel check to SKIP build.sh requirement, but got it")
	}
}

func TestCheckDjango_CustomHealthCheckPath(t *testing.T) {
	setupDjangoWorkspace := func(t *testing.T, urlsPy string) string {
		t.Helper()
		wsRoot := t.TempDir()
		appDir := filepath.Join(wsRoot, "myapp")
		if err := os.MkdirAll(appDir, 0o755); err != nil {
			t.Fatal(err)
		}

		reqs := "gunicorn==21.2.0\nwhitenoise==6.6.0\n"
		if err := os.WriteFile(filepath.Join(wsRoot, "requirements.txt"), []byte(reqs), 0o644); err != nil {
			t.Fatal(err)
		}
		buildSh := "#!/usr/bin/env bash\npython manage.py collectstatic --no-input\npython manage.py migrate\n"
		if err := os.WriteFile(filepath.Join(wsRoot, "build.sh"), []byte(buildSh), 0o644); err != nil {
			t.Fatal(err)
		}
		settingsPy := `import os
SECRET_KEY = os.environ.get('SECRET_KEY')
DEBUG = os.environ.get('RENDER') is None
ALLOWED_HOSTS = [os.environ.get('RENDER_EXTERNAL_HOSTNAME')]
MIDDLEWARE = ['whitenoise.middleware.WhiteNoiseMiddleware']
INSTALLED_APPS = []
STATIC_ROOT = 'staticfiles'
`
		if err := os.WriteFile(filepath.Join(appDir, "settings.py"), []byte(settingsPy), 0o644); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(appDir, "urls.py"), []byte(urlsPy), 0o644); err != nil {
			t.Fatal(err)
		}
		return wsRoot
	}

	urlsWithHealthzOnly := `from django.urls import path
urlpatterns = [
    path('healthz', lambda r: None),
]
`
	wsRoot := setupDjangoWorkspace(t, urlsWithHealthzOnly)
	sess := session.New(wsRoot)

	t.Run("default root path requires root view", func(t *testing.T) {
		chk := tools.CheckDjango{
			WorkspaceRoot: wsRoot,
			IsDeploy:      true,
			ProviderName:  "render",
		}
		res, err := chk.Execute(context.Background(), sess)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Success {
			t.Fatal("expected failure when root URL pattern is missing and HealthCheckPath is empty")
		}
		if !strings.Contains(res.Error, "No root URL pattern found") {
			t.Errorf("expected root URL pattern error, got: %s", res.Error)
		}
	})

	t.Run("custom HealthCheckPath passes without root view", func(t *testing.T) {
		chk := tools.CheckDjango{
			WorkspaceRoot:   wsRoot,
			IsDeploy:        true,
			ProviderName:    "render",
			HealthCheckPath: "/healthz",
		}
		res, err := chk.Execute(context.Background(), sess)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if !res.Success {
			t.Fatalf("expected custom HealthCheckPath to pass without root view, got: %s", res.Error)
		}
	})

	t.Run("custom HealthCheckPath missing from urls.py fails", func(t *testing.T) {
		chk := tools.CheckDjango{
			WorkspaceRoot:   wsRoot,
			IsDeploy:        true,
			ProviderName:    "render",
			HealthCheckPath: "/api/health",
		}
		res, err := chk.Execute(context.Background(), sess)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Success {
			t.Fatal("expected failure when custom HealthCheckPath is missing from urls.py")
		}
		if !strings.Contains(res.Error, "/api/health") {
			t.Errorf("expected error mentioning /api/health, got: %s", res.Error)
		}
	})
}
