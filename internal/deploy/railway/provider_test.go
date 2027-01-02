package railway

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/state"
)

func TestRailwayProvider_Deploy_HappyPath(t *testing.T) {
	sessDir := t.TempDir()
	workspaceDir := t.TempDir()

	proj := projectData{
		RailwayProjectID: ptr("proj_123"),
	}
	_ = state.SaveJSON(sessDir, "project.json", &proj)

	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			if name != "railway" {
				return "", errors.New("unexpected command")
			}
			cmd := strings.Join(args, " ")
			if args[0] == "status" {
				return "Project: proj_123 SUCCESS", nil
			}
			if args[0] == "up" {
				if !strings.Contains(cmd, "--detach") {
					t.Errorf("expected --detach in up args: %s", cmd)
				}
				return "Build complete. Deployed.", nil
			}
			if args[0] == "domain" {
				return "https://my-service.up.railway.app", nil
			}
			return "", errors.New("unexpected args: " + cmd)
		},
		runInteractiveFn: func(dir string, name string, args ...string) error { return nil },
	}

	provider := &RailwayProvider{Runner: runner}
	res, err := provider.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot: workspaceDir,
		SessionDir:    sessDir,
	})
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}

	if res.URL != "https://my-service.up.railway.app" {
		t.Errorf("unexpected URL: %s", res.URL)
	}
	if res.Provider != "railway" {
		t.Errorf("unexpected provider: %s", res.Provider)
	}
}

func TestRailwayProvider_Deploy_UnlinkedInitAndDatabase(t *testing.T) {
	sessDir := t.TempDir()
	workspaceDir := t.TempDir()

	proj := projectData{
		RequiresDatabase: ptr(true),
	}
	_ = state.SaveJSON(sessDir, "project.json", &proj)

	initCalled := false
	dbCalled := false

	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			cmd := strings.Join(args, " ")
			if args[0] == "status" {
				if !initCalled {
					return "", errors.New("No project linked")
				}
				return "Project: proj_new_999 SUCCESS", nil
			}
			if args[0] == "init" {
				initCalled = true
				return "Project ID: proj_new_999", nil
			}
			if args[0] == "add" && strings.Contains(cmd, "postgres") {
				dbCalled = true
				return "Postgres database added", nil
			}
			if args[0] == "up" {
				return "Deployed", nil
			}
			if args[0] == "domain" {
				return `{"domain": "newapp.up.railway.app"}`, nil
			}
			return "", errors.New("unexpected args: " + cmd)
		},
		runInteractiveFn: func(dir string, name string, args ...string) error { return nil },
	}

	provider := &RailwayProvider{Runner: runner}
	res, err := provider.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot: workspaceDir,
		SessionDir:    sessDir,
	})
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}
	if !initCalled {
		t.Error("expected railway init to be called")
	}
	if !dbCalled {
		t.Error("expected database provisioning to be called")
	}
	if res.URL != "https://newapp.up.railway.app" {
		t.Errorf("unexpected URL: %s", res.URL)
	}

	// Verify project ID was saved
	var updatedProj projectData
	_ = state.LoadJSON(sessDir, "project.json", &updatedProj)
	if updatedProj.RailwayProjectID == nil || *updatedProj.RailwayProjectID != "proj_new_999" {
		val := "<nil>"
		if updatedProj.RailwayProjectID != nil {
			val = *updatedProj.RailwayProjectID
		}
		t.Errorf("expected project ID proj_new_999 saved, got: %s", val)
	}
}

func TestRailwayProvider_Deploy_DjangoAutoDatabase(t *testing.T) {
	sessDir := t.TempDir()
	workspaceDir := t.TempDir()

	proj := projectData{
		Framework: ptr("django"),
	}
	_ = state.SaveJSON(sessDir, "project.json", &proj)

	dbCalled := false
	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			cmd := strings.Join(args, " ")
			if args[0] == "status" {
				return "Project: proj_django SUCCESS", nil
			}
			if args[0] == "add" && strings.Contains(cmd, "postgres") {
				dbCalled = true
				return "Postgres added", nil
			}
			if args[0] == "up" {
				return "Deployed", nil
			}
			if args[0] == "domain" {
				return "django-service.up.railway.app", nil
			}
			return "", errors.New("unexpected args: " + cmd)
		},
		runInteractiveFn: func(dir string, name string, args ...string) error { return nil },
	}

	provider := &RailwayProvider{Runner: runner}
	res, err := provider.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot: workspaceDir,
		SessionDir:    sessDir,
	})
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}
	if !dbCalled {
		t.Error("expected database provisioning for Django project")
	}
	if res.URL != "https://django-service.up.railway.app" {
		t.Errorf("unexpected URL: %s", res.URL)
	}
}

func TestRailwayProvider_HealthCheck(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	provider := &RailwayProvider{}
	err := provider.HealthCheck(context.Background(), &deploy.Deployment{URL: server.URL})
	if err != nil {
		t.Errorf("expected health check to pass, got: %v", err)
	}
}

func TestRailwayProvider_Deploy_ProviderRefFromCommitSHA(t *testing.T) {
	sessDir := t.TempDir()
	workspaceDir := t.TempDir()

	_ = state.SaveJSON(sessDir, "project.json", map[string]any{
		"railway_project_id": "proj_123",
		"git": map[string]any{
			"commit_sha": "abc123def456",
			"is_clean":   true,
		},
	})

	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			if args[0] == "status" {
				return "Project: proj_123 SUCCESS", nil
			}
			if args[0] == "up" {
				return "Build complete. Deployed.", nil
			}
			if args[0] == "domain" {
				return "https://my-service.up.railway.app", nil
			}
			return "", errors.New("unexpected args")
		},
		runInteractiveFn: func(dir string, name string, args ...string) error { return nil },
	}

	provider := &RailwayProvider{Runner: runner}
	res, err := provider.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot: workspaceDir,
		SessionDir:    sessDir,
	})
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}
	if res.ProviderRef != "abc123def456" {
		t.Errorf("expected ProviderRef=abc123def456, got %q", res.ProviderRef)
	}
}

func TestRailwayProvider_Deploy_DirtyTreeUsesDeployURL(t *testing.T) {
	sessDir := t.TempDir()
	workspaceDir := t.TempDir()

	_ = state.SaveJSON(sessDir, "project.json", map[string]any{
		"railway_project_id": "proj_123",
		"git": map[string]any{
			"commit_sha": "abc123def456",
			"is_clean":   false,
		},
	})

	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			if args[0] == "status" {
				return "Project: proj_123 SUCCESS", nil
			}
			if args[0] == "up" {
				return "Build complete. Deployed.", nil
			}
			if args[0] == "domain" {
				return "https://my-service.up.railway.app", nil
			}
			return "", errors.New("unexpected args")
		},
		runInteractiveFn: func(dir string, name string, args ...string) error { return nil },
	}

	provider := &RailwayProvider{Runner: runner}
	res, err := provider.Deploy(context.Background(), deploy.DeployInput{
		WorkspaceRoot: workspaceDir,
		SessionDir:    sessDir,
	})
	if err != nil {
		t.Fatalf("Deploy failed: %v", err)
	}
	if res.ProviderRef != "https://my-service.up.railway.app" {
		t.Errorf("expected ProviderRef to stay deploy URL on dirty tree, got %q", res.ProviderRef)
	}
}

func TestRailwayProvider_Rollback(t *testing.T) {
	var gotArgs []string
	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			if name == "railway" && len(args) > 0 && args[0] == "redeploy" {
				gotArgs = append([]string(nil), args...)
				return "Redeploy triggered", nil
			}
			return "", errors.New("unexpected command")
		},
		runInteractiveFn: func(dir string, name string, args ...string) error { return nil },
	}

	provider := &RailwayProvider{Runner: runner}
	err := provider.Rollback(context.Background(), &deploy.Deployment{
		URL:         "https://old.up.railway.app",
		ProviderRef: "deadbeef1234",
	}, deploy.DeployInput{WorkspaceRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("rollback failed: %v", err)
	}
	want := "redeploy -y --commit deadbeef1234"
	if got := strings.Join(gotArgs, " "); got != want {
		t.Errorf("expected args %q, got %q", want, got)
	}
}

func TestRailwayProvider_Rollback_FallbackWithoutYesFlag(t *testing.T) {
	var calls []string
	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			cmd := strings.Join(args, " ")
			calls = append(calls, cmd)
			if strings.Contains(cmd, "-y") {
				return "unknown flag -y", errors.New("exit status 1")
			}
			return "Redeploy triggered", nil
		},
		runInteractiveFn: func(dir string, name string, args ...string) error { return nil },
	}

	provider := &RailwayProvider{Runner: runner}
	err := provider.Rollback(context.Background(), &deploy.Deployment{
		URL:         "https://old.up.railway.app",
		ProviderRef: "deadbeef1234",
	}, deploy.DeployInput{WorkspaceRoot: t.TempDir()})
	if err != nil {
		t.Fatalf("expected fallback rollback to succeed, got: %v", err)
	}
	if len(calls) != 2 || calls[0] != "redeploy -y --commit deadbeef1234" || calls[1] != "redeploy --commit deadbeef1234" {
		t.Errorf("unexpected rollback command sequence: %#v", calls)
	}
}

func TestRailwayProvider_Rollback_RequiresCommitSHA(t *testing.T) {
	provider := &RailwayProvider{
		Runner: &fakeRunnerDynamic{
			lookPaths: map[string]bool{"railway": true},
			runFn: func(dir string, name string, args ...string) (string, error) {
				t.Fatalf("runner should not be invoked when ProviderRef is invalid: %v", args)
				return "", nil
			},
		},
	}

	cases := []struct {
		name string
		dep  *deploy.Deployment
	}{
		{name: "nil deployment", dep: nil},
		{name: "empty ProviderRef", dep: &deploy.Deployment{URL: "https://old.up.railway.app", ProviderRef: ""}},
		{name: "URL ProviderRef", dep: &deploy.Deployment{URL: "https://old.up.railway.app", ProviderRef: "https://old.up.railway.app"}},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := provider.Rollback(context.Background(), tc.dep, deploy.DeployInput{WorkspaceRoot: t.TempDir()})
			if err == nil {
				t.Fatal("expected error when ProviderRef is missing or a URL, got nil")
			}
			if !strings.Contains(err.Error(), "--commit") {
				t.Errorf("expected error mentioning --commit, got: %v", err)
			}
		})
	}
}

func TestHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_HELPER_PROCESS") != "1" {
		return
	}
	for _, arg := range os.Args[3:] {
		os.Stdout.WriteString(arg + "\n")
	}
	os.Exit(0)
}

func fakeExecCommandContext(ctx context.Context, command string, args ...string) *exec.Cmd {
	cs := []string{"-test.run=TestHelperProcess", "--", command}
	cs = append(cs, args...)
	cmd := exec.CommandContext(ctx, os.Args[0], cs...)
	cmd.Env = []string{"GO_WANT_HELPER_PROCESS=1"}
	return cmd
}

func TestRailwayProvider_Logs(t *testing.T) {
	origExec := execCommandContext
	execCommandContext = fakeExecCommandContext
	defer func() { execCommandContext = origExec }()

	provider := &RailwayProvider{}
	var buf bytes.Buffer
	err := provider.Logs(context.Background(), &deploy.Deployment{WorkspaceRoot: t.TempDir()}, &buf, true)
	if err != nil {
		t.Fatalf("Logs failed: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "logs") || !strings.Contains(out, "--follow") {
		t.Errorf("expected logs and --follow in output, got: %s", out)
	}
}

func ptr[T any](v T) *T {
	return &v
}

func TestRailwayProvider_WaitForDeploymentReady_LiveHTTP(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	provider := &RailwayProvider{
		HTTPClient: server.Client(),
	}

	err := provider.waitForDeploymentReady(context.Background(), t.TempDir(), server.URL, "", io.Discard)
	if err != nil {
		t.Fatalf("expected nil error on HTTP 200, got: %v", err)
	}
}

func TestRailwayProvider_WaitForDeploymentReady_FailedStatus(t *testing.T) {
	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			if args[0] == "status" {
				return "Service: web\nDeployment Status: CRASHED", nil
			}
			return "", nil
		},
	}

	provider := &RailwayProvider{
		Runner: runner,
	}

	err := provider.waitForDeploymentReady(context.Background(), t.TempDir(), "http://127.0.0.1:0/unreachable", "", io.Discard)
	if err == nil {
		t.Fatal("expected error on CRASHED status, got nil")
	}
	if !strings.Contains(err.Error(), "railway deployment failed in cloud") {
		t.Errorf("expected 'railway deployment failed in cloud', got: %v", err)
	}
}

func TestRailwayProvider_WaitForDeploymentReady_Timeout(t *testing.T) {
	runner := &fakeRunnerDynamic{
		lookPaths: map[string]bool{"railway": true},
		runFn: func(dir string, name string, args ...string) (string, error) {
			if args[0] == "status" {
				return "Service: web\nDeployment Status: BUILDING", nil
			}
			return "", nil
		},
	}

	provider := &RailwayProvider{
		Runner:       runner,
		PollInterval: 5 * time.Millisecond,
		PollTimeout:  25 * time.Millisecond,
	}

	var progressBuf bytes.Buffer
	origStdout := os.Stdout
	rPipe, wPipe, pipeErr := os.Pipe()
	if pipeErr != nil {
		t.Fatalf("os.Pipe: %v", pipeErr)
	}
	os.Stdout = wPipe

	err := provider.waitForDeploymentReady(context.Background(), t.TempDir(), "http://127.0.0.1:0/unreachable", "", &progressBuf)

	_ = wPipe.Close()
	os.Stdout = origStdout
	var stdoutBuf bytes.Buffer
	_, _ = stdoutBuf.ReadFrom(rPipe)
	_ = rPipe.Close()

	if err != nil {
		t.Fatalf("expected nil error on timeout, got: %v", err)
	}
	if stdoutBuf.Len() != 0 {
		t.Errorf("expected nothing written to os.Stdout, got %q", stdoutBuf.String())
	}
	if !strings.Contains(progressBuf.String(), ".") {
		t.Errorf("expected polling dots in ProgressWriter, got %q", progressBuf.String())
	}
	if !strings.Contains(progressBuf.String(), "Warning: railway deployment readiness polling timed out") {
		t.Errorf("expected timeout warning in ProgressWriter, got %q", progressBuf.String())
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRailwayProvider_Deploy_PreviewVsProd(t *testing.T) {
	cases := []struct {
		name      string
		env       string
		serviceID string
		wantEnv   bool
	}{
		{name: "preview passes --environment preview", env: "preview", wantEnv: true},
		{name: "preview with service ID scopes domain lookup", env: "preview", serviceID: "svc_456", wantEnv: true},
		{name: "production omits --environment", env: "production", wantEnv: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessDir := t.TempDir()
			wsDir := t.TempDir()
			proj := map[string]any{
				"railway_project_id": "proj_123",
			}
			if tc.serviceID != "" {
				proj["railway_service_id"] = tc.serviceID
			}
			_ = state.SaveJSON(sessDir, "project.json", proj)

			var upArgs []string
			var domainArgs []string
			runner := &fakeRunnerDynamic{
				lookPaths: map[string]bool{"railway": true},
				runFn: func(dir string, name string, args ...string) (string, error) {
					if args[0] == "status" {
						return "Project: proj_123 SUCCESS", nil
					}
					if args[0] == "up" {
						upArgs = append([]string(nil), args...)
						return "Deployed", nil
					}
					if args[0] == "domain" {
						domainArgs = append([]string(nil), args...)
						return "https://my-service.up.railway.app", nil
					}
					return "", errors.New("unexpected args")
				},
			}

			fakeHTTP := &http.Client{
				Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
					return &http.Response{
						StatusCode: http.StatusOK,
						Body:       http.NoBody,
						Header:     make(http.Header),
						Request:    req,
					}, nil
				}),
			}

			provider := &RailwayProvider{Runner: runner, HTTPClient: fakeHTTP}
			dep, err := provider.Deploy(context.Background(), deploy.DeployInput{
				WorkspaceRoot: wsDir,
				SessionDir:    sessDir,
				Environment:   tc.env,
			})
			if err != nil {
				t.Fatalf("Deploy failed: %v", err)
			}
			upCmd := strings.Join(upArgs, " ")
			if hasPreview := strings.Contains(upCmd, "--environment preview"); hasPreview != tc.wantEnv {
				t.Errorf("up args = %q, want --environment preview = %v", upCmd, tc.wantEnv)
			}
			domainCmd := strings.Join(domainArgs, " ")
			if hasPreview := strings.Contains(domainCmd, "--environment preview"); hasPreview != tc.wantEnv {
				t.Errorf("domain args = %q, want --environment preview = %v", domainCmd, tc.wantEnv)
			}
			if tc.serviceID != "" {
				wantSvc := "--service " + tc.serviceID
				if !strings.Contains(domainCmd, wantSvc) {
					t.Errorf("domain args = %q, want %q", domainCmd, wantSvc)
				}
			}
			if tc.env == "preview" {
				if dep.ProjectID != "proj_123" {
					t.Errorf("expected ProjectID proj_123, got %q", dep.ProjectID)
				}
				if dep.Environment != "preview" {
					t.Errorf("expected Environment preview, got %q", dep.Environment)
				}
			}
		})
	}

	t.Run("partial preview returned when readiness fails", func(t *testing.T) {
		sessDir := t.TempDir()
		wsDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"railway_project_id": "proj_123",
			"railway_service_id": "svc_456",
		})

		var pollStatusArgs []string
		statusCalls := 0
		runner := &fakeRunnerDynamic{
			lookPaths: map[string]bool{"railway": true},
			runFn: func(dir string, name string, args ...string) (string, error) {
				if args[0] == "status" {
					statusCalls++
					if statusCalls >= 2 {
						pollStatusArgs = append([]string(nil), args...)
					}
					return "Project: proj_123\nDeployment Status: CRASHED", nil
				}
				if args[0] == "up" {
					return "Deployed", nil
				}
				if args[0] == "domain" {
					return "https://my-service.up.railway.app", nil
				}
				return "", errors.New("unexpected args")
			},
		}

		fakeHTTP := &http.Client{
			Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusServiceUnavailable,
					Body:       http.NoBody,
					Header:     make(http.Header),
					Request:    req,
				}, nil
			}),
		}

		provider := &RailwayProvider{Runner: runner, HTTPClient: fakeHTTP}
		dep, err := provider.Deploy(context.Background(), deploy.DeployInput{
			WorkspaceRoot: wsDir,
			SessionDir:    sessDir,
			Environment:   "preview",
		})
		if err == nil || !strings.Contains(err.Error(), "railway deployment failed in cloud") {
			t.Fatalf("expected cloud failure error, got: %v", err)
		}
		if got := strings.Join(pollStatusArgs, " "); got != "status --environment preview" {
			t.Errorf("poll status args = %q, want %q", got, "status --environment preview")
		}
		if dep == nil {
			t.Fatal("expected partial preview deployment to be returned on readiness failure")
		}
		if dep.ProjectID != "proj_123" || dep.ServiceID != "svc_456" || dep.Environment != "preview" {
			t.Errorf("unexpected partial deployment: %+v", dep)
		}
		if dep.URL != "https://my-service.up.railway.app" {
			t.Errorf("expected URL on partial deployment, got %q", dep.URL)
		}
	})
}

func TestRailwayProvider_NotPreviewDeleter(t *testing.T) {
	var p deploy.Provider = &RailwayProvider{}
	if _, ok := p.(deploy.PreviewDeleter); ok {
		t.Fatal("RailwayProvider must not implement deploy.PreviewDeleter")
	}
	if _, ok := p.(deploy.Promoter); ok {
		t.Fatal("RailwayProvider must not implement deploy.Promoter")
	}
	if _, ok := p.(deploy.PreviewLister); ok {
		t.Fatal("RailwayProvider must not implement deploy.PreviewLister")
	}
}

func TestRailwayProvider_ListEnvKeys(t *testing.T) {
	t.Run("returns sorted keys only and passes service id", func(t *testing.T) {
		sessDir := t.TempDir()
		_ = state.SaveJSON(sessDir, "project.json", map[string]any{
			"railway_service_id": "svc_123",
		})

		var gotArgs []string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				gotArgs = append([]string(nil), args...)
				return `{"DATABASE_URL":"postgres://SECRET_DB","API_KEY":"SECRET_API"}`, nil
			},
		}

		p := &RailwayProvider{Runner: runner}
		keys, err := p.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: t.TempDir(),
			SessionDir:    sessDir,
			Environment:   "preview",
		})
		if err != nil {
			t.Fatalf("ListEnvKeys failed: %v", err)
		}
		wantArgs := "variable list --environment preview --json --service svc_123"
		if strings.Join(gotArgs, " ") != wantArgs {
			t.Errorf("args = %q, want %q", strings.Join(gotArgs, " "), wantArgs)
		}
		if strings.Join(keys, ",") != "API_KEY,DATABASE_URL" {
			t.Errorf("keys = %v, want [API_KEY DATABASE_URL]", keys)
		}
	})

	t.Run("error does not leak raw CLI output", func(t *testing.T) {
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				return `{"SECRET":"LEAKED_RAILWAY_VALUE"}`, errors.New("exit status 1")
			},
		}

		p := &RailwayProvider{Runner: runner}
		_, err := p.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: t.TempDir(),
			Environment:   "production",
		})
		if err == nil {
			t.Fatal("expected error, got nil")
		}
		if strings.Contains(err.Error(), "LEAKED_RAILWAY_VALUE") {
			t.Fatalf("secret value leaked in error message: %v", err)
		}
	})

	t.Run("does not set RAILWAY_TOKEN when RAILWAY_API_TOKEN is already set", func(t *testing.T) {
		t.Setenv("RAILWAY_API_TOKEN", "account-tok")
		origTok, hadTok := os.LookupEnv("RAILWAY_TOKEN")
		_ = os.Unsetenv("RAILWAY_TOKEN")
		defer func() {
			if hadTok {
				_ = os.Setenv("RAILWAY_TOKEN", origTok)
			} else {
				_ = os.Unsetenv("RAILWAY_TOKEN")
			}
		}()

		var sawRailwayToken string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				sawRailwayToken = os.Getenv("RAILWAY_TOKEN")
				return `{"API_KEY":"SECRET"}`, nil
			},
		}

		p := &RailwayProvider{Runner: runner}
		_, err := p.ListEnvKeys(context.Background(), deploy.DeployInput{
			WorkspaceRoot: t.TempDir(),
			Environment:   "production",
			Token:         "project-tok",
		})
		if err != nil {
			t.Fatalf("ListEnvKeys failed: %v", err)
		}
		if sawRailwayToken != "" {
			t.Fatalf("expected RAILWAY_TOKEN to remain unset when RAILWAY_API_TOKEN is set, got %q", sawRailwayToken)
		}
	})
}
