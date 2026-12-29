package netlify

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/state"
)

func TestNetlifyProvider_Deploy_SiteResolution(t *testing.T) {
	sessDir := t.TempDir()
	workspaceDir := t.TempDir()
	
	// Create a mock project.json with framework
	proj := projectData{
		Framework: ptr("react"),
	}
	_ = state.SaveJSON(sessDir, "project.json", &proj)
	
	// Create mock vite.config.js to force "dist" output dir
	_ = os.WriteFile(filepath.Join(workspaceDir, "vite.config.js"), []byte{}, 0644)

	calls := 0
	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"netlify": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			if name != "netlify" {
				return "", errors.New("unexpected cmd")
			}
			
			if args[0] == "sites:create" {
				calls++
				if calls == 1 {
					// Simulate a collision error on first attempt
					return "", errors.New("already taken")
				}
				// Succeed on second attempt
				return `{"id": "test-site-id-123"}`, nil
			}
			
			if args[0] == "deploy" {
				// Assert args
				cmdLine := strings.Join(args, " ")
				if !strings.Contains(cmdLine, "--site test-site-id-123") {
					t.Errorf("deploy missing site id, got %s", cmdLine)
				}
				if !strings.Contains(cmdLine, "--dir dist") {
					t.Errorf("deploy missing resolved dir, got %s", cmdLine)
				}
				return `{"url": "https://test.netlify.app"}`, nil
			}
			
			return "", errors.New("unexpected args")
		},
	}
	
	provider := &NetlifyProvider{Runner: runner}
	
	res, err := provider.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot: workspaceDir,
		SessionDir:    sessDir,
	})
	
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}
	if res.URL != "https://test.netlify.app" {
		t.Errorf("unexpected URL: %s", res.URL)
	}
	if calls != 2 {
		t.Errorf("expected 2 sites:create calls due to collision retry, got %d", calls)
	}
	
	// Check if project.json was updated with site ID
	var updatedProj projectData
	_ = state.LoadJSON(sessDir, "project.json", &updatedProj)
	if updatedProj.NetlifySiteID != "test-site-id-123" {
		t.Errorf("expected site ID to be saved, got %s", updatedProj.NetlifySiteID)
	}
	if res.SiteID != "test-site-id-123" {
		t.Errorf("expected Deployment.SiteID=test-site-id-123, got %q", res.SiteID)
	}
}

func TestNetlifyProvider_Rollback_RejectsMismatchedSiteID(t *testing.T) {
	sessDir := t.TempDir()
	_ = state.SaveJSON(sessDir, "project.json", map[string]any{
		"netlify_site_id": "site-current",
	})

	provider := &NetlifyProvider{}
	err := provider.Rollback(context.Background(), &deploy.Deployment{
		URL:         "https://old.netlify.app",
		Provider:    "netlify",
		ProviderRef: "dep-123",
		SiteID:      "site-other",
	}, deploy.DeployInput{
		SessionDir: sessDir,
		Token:      "test-token",
	})
	if err == nil {
		t.Fatal("expected error when deployment SiteID mismatches resolved site ID, got nil")
	}
	if !strings.Contains(err.Error(), "does not match resolved site") {
		t.Errorf("expected site mismatch error, got: %v", err)
	}
}

func TestNetlifyProvider_Rollback_CLISessionFallback(t *testing.T) {
	sessDir := t.TempDir()
	wsDir := t.TempDir()
	_ = state.SaveJSON(sessDir, "project.json", map[string]any{
		"netlify_site_id": "site-123",
	})

	var gotDir, gotName string
	var gotArgs []string
	runner := &fakeRunnerDynamic{
		runFn: func(dir string, name string, args ...string) (string, error) {
			gotDir = dir
			gotName = name
			gotArgs = args
			return `{}`, nil
		},
	}

	provider := &NetlifyProvider{Runner: runner}
	err := provider.Rollback(context.Background(), &deploy.Deployment{
		URL:         "https://old.netlify.app",
		Provider:    "netlify",
		ProviderRef: "dep-456",
		SiteID:      "site-123",
	}, deploy.DeployInput{
		WorkspaceRoot: wsDir,
		SessionDir:    sessDir,
		Token:         "",
	})
	if err != nil {
		t.Fatalf("expected CLI fallback to succeed, got: %v", err)
	}
	if gotDir != wsDir || gotName != "netlify" {
		t.Fatalf("unexpected runner call dir=%q name=%q", gotDir, gotName)
	}
	wantArgs := []string{"api", "restoreSiteDeploy", "--data", `{"site_id":"site-123","deploy_id":"dep-456"}`}
	if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
		t.Errorf("unexpected args: got %v, want %v", gotArgs, wantArgs)
	}
}

func TestNetlifyProvider_Deploy_PreviewVsProd(t *testing.T) {
	t.Run("preview uses context deploy-preview and prefers deploy_url", func(t *testing.T) {
		sessDir := t.TempDir()
		wsDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-123",
			"framework":       "react",
		})
		_ = os.WriteFile(filepath.Join(wsDir, "vite.config.js"), []byte{}, 0o644)

		var gotArgs []string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				if args[0] == "deploy" {
					gotArgs = append([]string(nil), args...)
					return `{"url": "https://prod.netlify.app", "deploy_url": "https://preview-abc.netlify.app", "deploy_id": "dep-1"}`, nil
				}
				return "", errors.New("unexpected args")
			},
		}

		p := &NetlifyProvider{Runner: runner}
		res, err := p.Deploy(context.Background(), deploy.DeployInput{
			WorkspaceRoot: wsDir,
			SessionDir:    sessDir,
			Environment:   "preview",
		})
		if err != nil {
			t.Fatalf("Deploy failed: %v", err)
		}
		cmdLine := strings.Join(gotArgs, " ")
		if strings.Contains(cmdLine, "--prod") {
			t.Errorf("expected preview deploy to omit --prod, got %s", cmdLine)
		}
		if !strings.Contains(cmdLine, "--context deploy-preview") {
			t.Errorf("expected preview deploy to include --context deploy-preview, got %s", cmdLine)
		}
		if res.URL != "https://preview-abc.netlify.app" {
			t.Errorf("expected deploy_url %q, got %q", "https://preview-abc.netlify.app", res.URL)
		}
	})

	t.Run("production uses --prod and prefers url", func(t *testing.T) {
		sessDir := t.TempDir()
		wsDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-123",
			"framework":       "react",
		})
		_ = os.WriteFile(filepath.Join(wsDir, "vite.config.js"), []byte{}, 0o644)

		var gotArgs []string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				if args[0] == "deploy" {
					gotArgs = append([]string(nil), args...)
					return `{"url": "https://prod.netlify.app", "deploy_url": "https://preview-abc.netlify.app", "deploy_id": "dep-2"}`, nil
				}
				return "", errors.New("unexpected args")
			},
		}

		p := &NetlifyProvider{Runner: runner}
		res, err := p.Deploy(context.Background(), deploy.DeployInput{
			WorkspaceRoot: wsDir,
			SessionDir:    sessDir,
			Environment:   "production",
		})
		if err != nil {
			t.Fatalf("Deploy failed: %v", err)
		}
		cmdLine := strings.Join(gotArgs, " ")
		if !strings.Contains(cmdLine, "--prod") {
			t.Errorf("expected production deploy to include --prod, got %s", cmdLine)
		}
		if strings.Contains(cmdLine, "--context") {
			t.Errorf("expected production deploy to omit --context, got %s", cmdLine)
		}
		if res.URL != "https://prod.netlify.app" {
			t.Errorf("expected url %q, got %q", "https://prod.netlify.app", res.URL)
		}
	})
}

func ptr(s string) *string {
	return &s
}
