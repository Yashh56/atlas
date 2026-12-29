package railway

import (
	"bytes"
	"context"
	"errors"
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

	err := provider.waitForDeploymentReady(context.Background(), t.TempDir(), server.URL)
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

	err := provider.waitForDeploymentReady(context.Background(), t.TempDir(), "http://127.0.0.1:0/unreachable")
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

	err := provider.waitForDeploymentReady(context.Background(), t.TempDir(), "http://127.0.0.1:0/unreachable")
	if err != nil {
		t.Fatalf("expected nil error on timeout, got: %v", err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

func TestRailwayProvider_Deploy_PreviewVsProd(t *testing.T) {
	cases := []struct {
		name    string
		env     string
		wantEnv bool
	}{
		{name: "preview passes --environment preview", env: "preview", wantEnv: true},
		{name: "production omits --environment", env: "production", wantEnv: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			sessDir := t.TempDir()
			wsDir := t.TempDir()
			_ = state.SaveJSON(sessDir, "project.json", map[string]any{
				"railway_project_id": "proj_123",
			})

			var upArgs []string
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
					if args[0] == "deployment" {
						return `[{"id":"dep_prev_1"}]`, nil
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
			cmdLine := strings.Join(upArgs, " ")
			hasPreview := strings.Contains(cmdLine, "--environment preview")
			if hasPreview != tc.wantEnv {
				t.Errorf("up args = %q, want --environment preview = %v", cmdLine, tc.wantEnv)
			}
			if tc.env == "preview" {
				if dep.ProviderRef != "dep_prev_1" {
					t.Errorf("expected ProviderRef dep_prev_1, got %q", dep.ProviderRef)
				}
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

		runner := &fakeRunnerDynamic{
			lookPaths: map[string]bool{"railway": true},
			runFn: func(dir string, name string, args ...string) (string, error) {
				if args[0] == "status" {
					return "Project: proj_123\nDeployment Status: CRASHED", nil
				}
				if args[0] == "up" {
					return "Deployed", nil
				}
				if args[0] == "deployment" {
					return `[{"id":"dep_prev_crash"}]`, nil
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
		if dep == nil {
			t.Fatal("expected partial preview deployment to be returned on readiness failure")
		}
		if dep.ProviderRef != "dep_prev_crash" || dep.ProjectID != "proj_123" || dep.ServiceID != "svc_456" || dep.Environment != "preview" {
			t.Errorf("unexpected partial deployment: %+v", dep)
		}
		if dep.URL != "https://my-service.up.railway.app" {
			t.Errorf("expected URL on partial deployment, got %q", dep.URL)
		}
	})
}

func TestRailwayProvider_DeletePreview(t *testing.T) {
	t.Run("without ServiceID", func(t *testing.T) {
		sessDir := t.TempDir()
		wsDir := t.TempDir()

		var downArgs []string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				if name != "railway" {
					t.Fatalf("unexpected command %q", name)
				}
				if args[0] == "deployment" {
					return `[{"id":"dep_prev_1"}]`, nil
				}
				downArgs = append([]string(nil), args...)
				return "done", nil
			},
		}

		p := &RailwayProvider{Runner: runner}
		err := p.DeletePreview(context.Background(), &deploy.Deployment{
			Provider:    "railway",
			ProjectID:   "proj_123",
			Environment: "preview",
			ProviderRef: "dep_prev_1",
		}, deploy.DeployInput{
			WorkspaceRoot: wsDir,
			SessionDir:    sessDir,
		})
		if err != nil {
			t.Fatalf("DeletePreview failed: %v", err)
		}
		want := "down --environment preview --yes --project proj_123"
		if got := strings.Join(downArgs, " "); got != want {
			t.Errorf("got args %q, want %q", got, want)
		}
	})

	t.Run("with ServiceID", func(t *testing.T) {
		sessDir := t.TempDir()
		wsDir := t.TempDir()

		var downArgs []string
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				if name != "railway" {
					t.Fatalf("unexpected command %q", name)
				}
				if args[0] == "deployment" {
					return `[{"id":"dep_prev_1"}]`, nil
				}
				downArgs = append([]string(nil), args...)
				return "done", nil
			},
		}

		p := &RailwayProvider{Runner: runner}
		err := p.DeletePreview(context.Background(), &deploy.Deployment{
			Provider:    "railway",
			ProjectID:   "proj_123",
			ServiceID:   "svc-999",
			Environment: "preview",
			ProviderRef: "dep_prev_1",
		}, deploy.DeployInput{
			WorkspaceRoot: wsDir,
			SessionDir:    sessDir,
		})
		if err != nil {
			t.Fatalf("DeletePreview failed: %v", err)
		}
		want := "down --environment preview --yes --project proj_123 --service svc-999"
		if got := strings.Join(downArgs, " "); got != want {
			t.Errorf("got args %q, want %q", got, want)
		}
	})

	t.Run("mismatched latest deployment ID refuses down", func(t *testing.T) {
		downCalled := false
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				if args[0] == "deployment" {
					return `[{"id":"dep_other_2"}]`, nil
				}
				if args[0] == "down" {
					downCalled = true
				}
				return "", nil
			},
		}

		p := &RailwayProvider{Runner: runner}
		err := p.DeletePreview(context.Background(), &deploy.Deployment{
			Provider:    "railway",
			ProjectID:   "proj_123",
			ServiceID:   "svc-999",
			Environment: "preview",
			ProviderRef: "dep_prev_1",
		}, deploy.DeployInput{WorkspaceRoot: t.TempDir()})
		if err == nil || !strings.Contains(err.Error(), "does not match recorded preview") {
			t.Fatalf("expected mismatch error, got: %v", err)
		}
		if downCalled {
			t.Fatal("railway down must not be called when latest deployment ID does not match")
		}
	})

	t.Run("missing or non-preview environment refuses down", func(t *testing.T) {
		runner := &fakeRunnerDynamic{
			runFn: func(dir string, name string, args ...string) (string, error) {
				t.Fatalf("runner must not be called for invalid environment, got %v", args)
				return "", nil
			},
		}
		p := &RailwayProvider{Runner: runner}
		for _, env := range []string{"", "production", "staging"} {
			err := p.DeletePreview(context.Background(), &deploy.Deployment{
				Provider:    "railway",
				ProjectID:   "proj_123",
				Environment: env,
				ProviderRef: "dep_prev_1",
			}, deploy.DeployInput{WorkspaceRoot: t.TempDir()})
			if err == nil || !strings.Contains(err.Error(), "refusing to delete deployment with environment") {
				t.Errorf("env=%q: expected refusal error, got %v", env, err)
			}
		}
	})
}
