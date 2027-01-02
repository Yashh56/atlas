package netlify

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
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

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestNetlifyProvider_DeletePreview(t *testing.T) {
	t.Run("token DELETE sends HTTP DELETE with bearer auth", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-123",
		})

		var gotMethod, gotURL, gotAuth string
		origTransport := http.DefaultClient.Transport
		http.DefaultClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotMethod = req.Method
			gotURL = req.URL.String()
			gotAuth = req.Header.Get("Authorization")
			return &http.Response{
				StatusCode: http.StatusNoContent,
				Body:       io.NopCloser(strings.NewReader("")),
				Header:     make(http.Header),
			}, nil
		})
		defer func() { http.DefaultClient.Transport = origTransport }()

		p := &NetlifyProvider{}
		err := p.DeletePreview(context.Background(), &deploy.Deployment{
			URL:         "https://preview.netlify.app",
			Provider:    "netlify",
			ProviderRef: "dep-789",
			SiteID:      "site-123",
		}, deploy.DeployInput{
			SessionDir: sessDir,
			Token:      "tok-abc",
		})
		if err != nil {
			t.Fatalf("DeletePreview failed: %v", err)
		}
		if gotMethod != http.MethodDelete {
			t.Errorf("expected DELETE, got %q", gotMethod)
		}
		wantURL := "https://api.netlify.com/api/v1/sites/site-123/deploys/dep-789"
		if gotURL != wantURL {
			t.Errorf("expected URL %q, got %q", wantURL, gotURL)
		}
		if gotAuth != "Bearer tok-abc" {
			t.Errorf("expected Authorization Bearer tok-abc, got %q", gotAuth)
		}
	})

	t.Run("CLI session fallback calls deleteSiteDeploy", func(t *testing.T) {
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
				gotArgs = append([]string(nil), args...)
				return `{}`, nil
			},
		}

		p := &NetlifyProvider{Runner: runner}
		err := p.DeletePreview(context.Background(), &deploy.Deployment{
			URL:         "https://preview.netlify.app",
			Provider:    "netlify",
			ProviderRef: "dep-456",
			SiteID:      "site-123",
		}, deploy.DeployInput{
			WorkspaceRoot: wsDir,
			SessionDir:    sessDir,
		})
		if err != nil {
			t.Fatalf("expected CLI fallback to succeed, got: %v", err)
		}
		if gotDir != wsDir || gotName != "netlify" {
			t.Fatalf("unexpected runner call dir=%q name=%q", gotDir, gotName)
		}
		wantArgs := []string{"api", "deleteSiteDeploy", "--data", `{"site_id":"site-123","deploy_id":"dep-456"}`}
		if strings.Join(gotArgs, "|") != strings.Join(wantArgs, "|") {
			t.Errorf("unexpected args: got %v, want %v", gotArgs, wantArgs)
		}
	})

	t.Run("rejects mismatched site ID", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-current",
		})

		p := &NetlifyProvider{}
		err := p.DeletePreview(context.Background(), &deploy.Deployment{
			Provider:    "netlify",
			ProviderRef: "dep-123",
			SiteID:      "site-other",
		}, deploy.DeployInput{
			SessionDir: sessDir,
			Token:      "tok",
		})
		if err == nil || !strings.Contains(err.Error(), "does not match resolved site") {
			t.Fatalf("expected site mismatch error, got: %v", err)
		}
	})

	t.Run("rejects missing ProviderRef", func(t *testing.T) {
		p := &NetlifyProvider{}
		err := p.DeletePreview(context.Background(), &deploy.Deployment{
			URL:      "https://preview.netlify.app",
			Provider: "netlify",
		}, deploy.DeployInput{})
		if err == nil || !strings.Contains(err.Error(), "ProviderRef") {
			t.Fatalf("expected missing ProviderRef error, got: %v", err)
		}
	})
}

func TestNetlifyProvider_ListEnvKeys(t *testing.T) {
	t.Run("returns sorted keys only, passes --site, and maps preview to deploy-preview", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-env-42",
		})

		var gotArgs []string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				gotArgs = append([]string(nil), args...)
				return `{"STRIPE_KEY":"SUPER_SECRET_STRIPE","API_KEY":"SUPER_SECRET_API"}`, nil
			},
		}

		p := &NetlifyProvider{Runner: runner}
		keys, err := p.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: t.TempDir(),
			SessionDir:    sessDir,
			Environment:   "preview",
			Token:         "tok_123",
		})
		if err != nil {
			t.Fatalf("ListEnvKeys failed: %v", err)
		}
		wantArgs := "env:list --context deploy-preview --site site-env-42 --json --auth tok_123"
		if strings.Join(gotArgs, " ") != wantArgs {
			t.Errorf("args = %q, want %q", strings.Join(gotArgs, " "), wantArgs)
		}
		if strings.Join(keys, ",") != "API_KEY,STRIPE_KEY" {
			t.Errorf("keys = %v, want [API_KEY STRIPE_KEY]", keys)
		}
		for _, k := range keys {
			if strings.Contains(k, "SUPER_SECRET") {
				t.Fatalf("secret value leaked in key slice: %q", k)
			}
		}
	})

	t.Run("error does not leak raw CLI output", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-env-42",
		})

		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				return `{"LEAK":"VERY_SECRET_VALUE"}`, errors.New("exit status 1")
			},
		}

		p := &NetlifyProvider{Runner: runner}
		_, err := p.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: t.TempDir(),
			SessionDir:    sessDir,
			Environment:   "production",
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if strings.Contains(err.Error(), "VERY_SECRET_VALUE") {
			t.Fatalf("secret value leaked in error message: %v", err)
		}
	})

	t.Run("fails fast when site ID is missing", func(t *testing.T) {
		p := &NetlifyProvider{Runner: &fakeRunnerDynamic{}}
		_, err := p.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: t.TempDir(),
			SessionDir:    t.TempDir(),
			Environment:   "production",
		})
		if err == nil || !strings.Contains(err.Error(), "netlify_site_id") {
			t.Fatalf("expected missing netlify_site_id error, got: %v", err)
		}
	})
}

func TestNetlifyProvider_Promote(t *testing.T) {
	t.Run("token POST sends restore request", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-123",
		})

		var gotMethod, gotURL, gotAuth string
		origTransport := http.DefaultClient.Transport
		http.DefaultClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			gotMethod = req.Method
			gotURL = req.URL.String()
			gotAuth = req.Header.Get("Authorization")
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ssl_url":"https://prod.netlify.app","url":"http://prod.netlify.app"}`)),
				Header:     make(http.Header),
			}, nil
		})
		defer func() { http.DefaultClient.Transport = origTransport }()

		p := &NetlifyProvider{}
		promoted, err := p.Promote(context.Background(), &deploy.Deployment{
			URL:         "https://preview.netlify.app",
			Provider:    "netlify",
			ProviderRef: "dep-999",
			SiteID:      "site-123",
		}, deploy.DeployInput{
			SessionDir: sessDir,
			Token:      "tok-prom",
		})
		if err != nil {
			t.Fatalf("Promote failed: %v", err)
		}
		if promoted == nil || promoted.Environment != "production" || promoted.ProviderRef != "dep-999" || promoted.SiteID != "site-123" || promoted.URL != "https://prod.netlify.app" {
			t.Fatalf("unexpected promoted deployment: %+v", promoted)
		}
		if gotMethod != http.MethodPost {
			t.Errorf("expected POST, got %q", gotMethod)
		}
		wantURL := "https://api.netlify.com/api/v1/sites/site-123/deploys/dep-999/restore"
		if gotURL != wantURL {
			t.Errorf("expected URL %q, got %q", wantURL, gotURL)
		}
		if gotAuth != "Bearer tok-prom" {
			t.Errorf("expected Authorization Bearer tok-prom, got %q", gotAuth)
		}
	})

	t.Run("rejects mismatched site ID", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-current",
		})

		p := &NetlifyProvider{}
		_, err := p.Promote(context.Background(), &deploy.Deployment{
			Provider:    "netlify",
			ProviderRef: "dep-123",
			SiteID:      "site-other",
		}, deploy.DeployInput{
			SessionDir: sessDir,
			Token:      "tok",
		})
		if err == nil || !strings.Contains(err.Error(), "does not match resolved site") {
			t.Fatalf("expected site mismatch error, got: %v", err)
		}
	})
}

func TestNetlifyProvider_ListPreviews(t *testing.T) {
	t.Run("single page", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-123",
		})

		payload := `[
			{"id":"dep-prod","context":"production","url":"https://app.netlify.app"},
			{"id":"dep-p1","context":"deploy-preview","deploy_ssl_url":"https://p1--app.netlify.app","deploy_url":"http://p1--app.netlify.app"},
			{"id":"dep-p2","context":"deploy-preview","deploy_url":"https://p2--app.netlify.app"}
		]`

		origTransport := http.DefaultClient.Transport
		http.DefaultClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			wantURL := "https://api.netlify.com/api/v1/sites/site-123/deploys?per_page=100&page=1"
			if req.Method != http.MethodGet || req.URL.String() != wantURL {
				t.Errorf("unexpected request: %s %s (want %s)", req.Method, req.URL.String(), wantURL)
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(payload)),
				Header:     make(http.Header),
			}, nil
		})
		defer func() { http.DefaultClient.Transport = origTransport }()

		p := &NetlifyProvider{}
		previews, err := p.ListPreviews(context.Background(), deploy.DeployInput{
			SessionDir: sessDir,
			Token:      "tok-list",
		})
		if err != nil {
			t.Fatalf("ListPreviews failed: %v", err)
		}
		if len(previews) != 2 {
			t.Fatalf("expected 2 deploy-preview items, got %d: %+v", len(previews), previews)
		}
		if previews[0].ProviderRef != "dep-p1" || previews[0].URL != "https://p1--app.netlify.app" || previews[0].SiteID != "site-123" || previews[0].Environment != "preview" {
			t.Errorf("unexpected preview[0]: %+v", previews[0])
		}
		if previews[1].ProviderRef != "dep-p2" || previews[1].URL != "https://p2--app.netlify.app" {
			t.Errorf("unexpected preview[1]: %+v", previews[1])
		}
	})

	t.Run("paginates across multiple pages", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-123",
		})

		page1 := make([]netlifyDeployItem, 100)
		for i := range page1 {
			ctx := "production"
			if i == 99 {
				ctx = "deploy-preview"
			}
			page1[i] = netlifyDeployItem{
				ID:           fmt.Sprintf("dep-p1-%d", i),
				Context:      ctx,
				DeploySSLURL: fmt.Sprintf("https://p1-%d.netlify.app", i),
			}
		}
		page2 := []netlifyDeployItem{
			{ID: "dep-p2-0", Context: "deploy-preview", DeploySSLURL: "https://p2-0.netlify.app"},
			{ID: "dep-p2-1", Context: "production", URL: "https://app.netlify.app"},
		}
		page1Bytes, _ := json.Marshal(page1)
		page2Bytes, _ := json.Marshal(page2)

		var pagesRequested []string
		origTransport := http.DefaultClient.Transport
		http.DefaultClient.Transport = roundTripFunc(func(req *http.Request) (*http.Response, error) {
			pagesRequested = append(pagesRequested, req.URL.Query().Get("page"))
			if req.URL.Query().Get("page") == "1" {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(string(page1Bytes))),
					Header:     make(http.Header),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(string(page2Bytes))),
				Header:     make(http.Header),
			}, nil
		})
		defer func() { http.DefaultClient.Transport = origTransport }()

		p := &NetlifyProvider{}
		previews, err := p.ListPreviews(context.Background(), deploy.DeployInput{
			SessionDir: sessDir,
			Token:      "tok-list",
		})
		if err != nil {
			t.Fatalf("ListPreviews failed: %v", err)
		}
		if strings.Join(pagesRequested, ",") != "1,2" {
			t.Errorf("pages requested = %v, want [1 2]", pagesRequested)
		}
		if len(previews) != 2 {
			t.Fatalf("expected 2 previews across 2 pages, got %d: %+v", len(previews), previews)
		}
		if previews[0].ProviderRef != "dep-p1-99" || previews[1].ProviderRef != "dep-p2-0" {
			t.Errorf("unexpected preview refs: %s, %s", previews[0].ProviderRef, previews[1].ProviderRef)
		}
	})

	t.Run("paginates CLI listSiteDeploys across multiple pages", func(t *testing.T) {
		sessDir := t.TempDir()
		wsDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"netlify_site_id": "site-cli-123",
		})

		page1 := make([]netlifyDeployItem, 100)
		for i := range page1 {
			ctx := "production"
			if i == 0 {
				ctx = "deploy-preview"
			}
			page1[i] = netlifyDeployItem{
				ID:           fmt.Sprintf("dep-cli-p1-%d", i),
				Context:      ctx,
				DeploySSLURL: fmt.Sprintf("https://cli-p1-%d.netlify.app", i),
			}
		}
		page2 := []netlifyDeployItem{
			{ID: "dep-cli-p2-0", Context: "deploy-preview", DeploySSLURL: "https://cli-p2-0.netlify.app"},
		}
		page1Bytes, _ := json.Marshal(page1)
		page2Bytes, _ := json.Marshal(page2)

		var payloads []string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				if len(args) != 4 || args[0] != "api" || args[1] != "listSiteDeploys" || args[2] != "--data" {
					t.Errorf("unexpected CLI args: %v", args)
				}
				payloads = append(payloads, args[3])
				if len(payloads) == 1 {
					return string(page1Bytes), nil
				}
				return string(page2Bytes), nil
			},
		}

		p := &NetlifyProvider{Runner: runner}
		previews, err := p.ListPreviews(context.Background(), deploy.DeployInput{
			WorkspaceRoot: wsDir,
			SessionDir:    sessDir,
		})
		if err != nil {
			t.Fatalf("ListPreviews CLI failed: %v", err)
		}
		if len(payloads) != 2 {
			t.Fatalf("expected 2 CLI pages requested, got %d: %v", len(payloads), payloads)
		}
		if payloads[0] != `{"site_id":"site-cli-123","page":1,"per_page":100}` {
			t.Errorf("unexpected page 1 payload: %s", payloads[0])
		}
		if payloads[1] != `{"site_id":"site-cli-123","page":2,"per_page":100}` {
			t.Errorf("unexpected page 2 payload: %s", payloads[1])
		}
		if len(previews) != 2 {
			t.Fatalf("expected 2 previews across 2 CLI pages, got %d: %+v", len(previews), previews)
		}
		if previews[0].ProviderRef != "dep-cli-p1-0" || previews[1].ProviderRef != "dep-cli-p2-0" {
			t.Errorf("unexpected preview refs: %s, %s", previews[0].ProviderRef, previews[1].ProviderRef)
		}
	})
}
