package vercel

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"testing"

	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/state"
)

func TestParseVercelURL(t *testing.T) {
	tests := []struct {
		name    string
		output  string
		wantURL string
		wantErr bool
	}{
		{
			name: "realistic success",
			output: `Vercel CLI 34.0.0
Inspect: https://vercel.com/yash/todo-app/1234
Production: https://todo-app-abc123.vercel.app
`,
			wantURL: "https://todo-app-abc123.vercel.app",
			wantErr: false,
		},
		{
			name: "garbage output",
			output: `Deploying...
Error: Something went wrong
`,
			wantURL: "",
			wantErr: true,
		},
		{
			name: "multiple urls uses last",
			output: `
https://old.vercel.app
https://new.vercel.app
`,
			wantURL: "https://new.vercel.app",
			wantErr: false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := parseVercelURL(tt.output)
			if (err != nil) != tt.wantErr {
				t.Errorf("parseVercelURL() error = %v, wantErr %v", err, tt.wantErr)
				return
			}
			if got != tt.wantURL {
				t.Errorf("parseVercelURL() = %v, want %v", got, tt.wantURL)
			}
		})
	}
}

func TestBuildDeployArgs_PreviewVsProd(t *testing.T) {
	previewArgs := buildDeployArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		Environment:   "preview",
	})
	if slices.Contains(previewArgs, "--prod") {
		t.Errorf("expected preview args to omit --prod, got %v", previewArgs)
	}

	prodArgs := buildDeployArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		Environment:   "production",
	})
	if !slices.Contains(prodArgs, "--prod") {
		t.Errorf("expected production args to include --prod, got %v", prodArgs)
	}
}

func TestBuildDeletePreviewArgs(t *testing.T) {
	tests := []struct {
		name    string
		dep     *deploy.Deployment
		in      deploy.DeployInput
		want    []string
		wantErr bool
	}{
		{
			name: "uses ProviderRef without token",
			dep:  &deploy.Deployment{ProviderRef: "dpl_123", URL: "https://preview.vercel.app"},
			in:   deploy.DeployInput{},
			want: []string{"remove", "dpl_123", "--safe", "--yes"},
		},
		{
			name: "falls back to URL with token",
			dep:  &deploy.Deployment{URL: "https://preview.vercel.app"},
			in:   deploy.DeployInput{Token: "tok_secret"},
			want: []string{"remove", "https://preview.vercel.app", "--safe", "--yes", "--token", "tok_secret"},
		},
		{
			name:    "empty target errors",
			dep:     &deploy.Deployment{},
			in:      deploy.DeployInput{},
			wantErr: true,
		},
		{
			name:    "nil deployment errors",
			dep:     nil,
			in:      deploy.DeployInput{},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildDeletePreviewArgs(tt.dep, tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("buildDeletePreviewArgs() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !slices.Equal(got, tt.want) {
				t.Errorf("buildDeletePreviewArgs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestBuildListEnvKeysArgs(t *testing.T) {
	t.Setenv("GITHUB_HEAD_REF", "")
	t.Setenv("GITHUB_REF_NAME", "")

	previewArgs := buildListEnvKeysArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		Environment:   "preview",
		Token:         "tok_p",
	})
	wantPreview := []string{"env", "list", "preview", "--cwd", "/tmp/app", "--token", "tok_p"}
	if !slices.Equal(previewArgs, wantPreview) {
		t.Errorf("preview args = %v, want %v", previewArgs, wantPreview)
	}

	prodArgs := buildListEnvKeysArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		Environment:   "production",
	})
	wantProd := []string{"env", "list", "production", "--cwd", "/tmp/app"}
	if !slices.Equal(prodArgs, wantProd) {
		t.Errorf("prod args = %v, want %v", prodArgs, wantProd)
	}

	sessDir := t.TempDir()
	if err := state.SaveJSON(sessDir, "project.json", map[string]any{
		"git": map[string]any{"branch": "feat/pr-preview"},
	}); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}
	branchArgs := buildListEnvKeysArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		SessionDir:    sessDir,
		Environment:   "preview",
		Token:         "tok_p",
	})
	wantBranch := []string{"env", "list", "preview", "feat/pr-preview", "--cwd", "/tmp/app", "--token", "tok_p"}
	if !slices.Equal(branchArgs, wantBranch) {
		t.Errorf("preview branch args = %v, want %v", branchArgs, wantBranch)
	}

	headSessDir := t.TempDir()
	if err := state.SaveJSON(headSessDir, "project.json", map[string]any{
		"git": map[string]any{"branch": "HEAD"},
	}); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}
	headArgs := buildListEnvKeysArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		SessionDir:    headSessDir,
		Environment:   "preview",
	})
	wantHead := []string{"env", "list", "preview", "--cwd", "/tmp/app"}
	if !slices.Equal(headArgs, wantHead) {
		t.Errorf("preview HEAD args = %v, want %v", headArgs, wantHead)
	}

	t.Setenv("GITHUB_HEAD_REF", "feat/ci-branch")
	t.Setenv("GITHUB_REF_NAME", "refs-fallback")
	ciHeadArgs := buildListEnvKeysArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		SessionDir:    headSessDir,
		Environment:   "preview",
	})
	wantCIHead := []string{"env", "list", "preview", "feat/ci-branch", "--cwd", "/tmp/app"}
	if !slices.Equal(ciHeadArgs, wantCIHead) {
		t.Errorf("preview GITHUB_HEAD_REF args = %v, want %v", ciHeadArgs, wantCIHead)
	}

	t.Setenv("GITHUB_HEAD_REF", "")
	t.Setenv("GITHUB_REF_NAME", "feat/ref-name")
	ciRefArgs := buildListEnvKeysArgs(deploy.DeployInput{
		WorkspaceRoot: "/tmp/app",
		SessionDir:    headSessDir,
		Environment:   "preview",
	})
	wantCIRef := []string{"env", "list", "preview", "feat/ref-name", "--cwd", "/tmp/app"}
	if !slices.Equal(ciRefArgs, wantCIRef) {
		t.Errorf("preview GITHUB_REF_NAME args = %v, want %v", ciRefArgs, wantCIRef)
	}
}

func TestBuildListPreviewsArgs(t *testing.T) {
	unlinkedDir := t.TempDir()
	if _, err := buildListPreviewsArgs(deploy.DeployInput{WorkspaceRoot: unlinkedDir}); err == nil {
		t.Fatal("expected error for unlinked workspace without .vercel/project.json, got nil")
	}

	wsDir := t.TempDir()
	if err := state.SaveJSON(filepath.Join(wsDir, ".vercel"), "project.json", map[string]any{
		"projectName": "vite-react",
	}); err != nil {
		t.Fatalf("SaveJSON: %v", err)
	}
	got, err := buildListPreviewsArgs(deploy.DeployInput{
		WorkspaceRoot: wsDir,
		Token:         "tok_ls",
	})
	if err != nil {
		t.Fatalf("buildListPreviewsArgs error: %v", err)
	}
	want := []string{"ls", "vite-react", "--environment", "preview", "--cwd", wsDir, "--token", "tok_ls"}
	if !slices.Equal(got, want) {
		t.Errorf("buildListPreviewsArgs = %v, want %v", got, want)
	}

	idOnlyDir := t.TempDir()
	if err := state.SaveJSON(filepath.Join(idOnlyDir, ".vercel"), "project.json", map[string]any{
		"projectId": "prj_123456",
	}); err != nil {
		t.Fatalf("SaveJSON id-only: %v", err)
	}
	gotID, err := buildListPreviewsArgs(deploy.DeployInput{
		WorkspaceRoot: idOnlyDir,
		Token:         "tok_ls",
	})
	if err != nil {
		t.Fatalf("buildListPreviewsArgs id-only error: %v", err)
	}
	wantID := []string{"ls", "prj_123456", "--environment", "preview", "--cwd", idOnlyDir, "--token", "tok_ls"}
	if !slices.Equal(gotID, wantID) {
		t.Errorf("buildListPreviewsArgs id-only = %v, want %v", gotID, wantID)
	}

	scopedDir := t.TempDir()
	if err := state.SaveJSON(filepath.Join(scopedDir, ".vercel"), "project.json", map[string]any{
		"projectName": "vite-react",
		"orgId":       "team_987654",
	}); err != nil {
		t.Fatalf("SaveJSON scoped: %v", err)
	}
	gotScoped, err := buildListPreviewsArgs(deploy.DeployInput{
		WorkspaceRoot: scopedDir,
		Token:         "tok_ls",
	})
	if err != nil {
		t.Fatalf("buildListPreviewsArgs scoped error: %v", err)
	}
	wantScoped := []string{"ls", "vite-react", "--environment", "preview", "--cwd", scopedDir, "--scope", "team_987654", "--token", "tok_ls"}
	if !slices.Equal(gotScoped, wantScoped) {
		t.Errorf("buildListPreviewsArgs scoped = %v, want %v", gotScoped, wantScoped)
	}
}

func TestParseVercelEnvKeys_KeysOnlySortedDeduped(t *testing.T) {
	tabular := `Vercel CLI 39.0.0
 name               value               environments        created
 STRIPE_KEY         sk_live_SECRET123   Production          2d ago
 DATABASE_URL       postgres://pw       Production, Preview 5d ago
 STRIPE_KEY         sk_prev_SECRET456   Preview             1d ago
 api_key            sk_lower_SECRET789  Production          1d ago
 123_INVALID        ignored             Production          1d ago
`
	got := parseVercelEnvKeys(tabular)
	want := []string{"DATABASE_URL", "STRIPE_KEY", "api_key"}
	if !slices.Equal(got, want) {
		t.Errorf("parseVercelEnvKeys(tabular) = %v, want %v", got, want)
	}

	jsonOut := `{"Z_KEY":"super_secret_z","A_KEY":"super_secret_a","api_key":"lower_ok","bad-key":"ignored"}`
	gotJSON := parseVercelEnvKeys(jsonOut)
	wantJSON := []string{"A_KEY", "Z_KEY", "api_key"}
	if !slices.Equal(gotJSON, wantJSON) {
		t.Errorf("parseVercelEnvKeys(json) = %v, want %v", gotJSON, wantJSON)
	}
}

func TestBuildPromoteArgs(t *testing.T) {
	tests := []struct {
		name    string
		dep     *deploy.Deployment
		in      deploy.DeployInput
		want    []string
		wantErr bool
	}{
		{
			name: "uses ProviderRef with token",
			dep:  &deploy.Deployment{ProviderRef: "dpl_abc", URL: "https://prev.vercel.app"},
			in:   deploy.DeployInput{WorkspaceRoot: "/tmp/app", Token: "tok_1"},
			want: []string{"promote", "dpl_abc", "--yes", "--timeout", "3m", "--cwd", "/tmp/app", "--token", "tok_1"},
		},
		{
			name: "falls back to URL",
			dep:  &deploy.Deployment{URL: "https://prev.vercel.app"},
			in:   deploy.DeployInput{WorkspaceRoot: "/tmp/app"},
			want: []string{"promote", "https://prev.vercel.app", "--yes", "--timeout", "3m", "--cwd", "/tmp/app"},
		},
		{
			name:    "empty target errors",
			dep:     &deploy.Deployment{},
			in:      deploy.DeployInput{WorkspaceRoot: "/tmp/app"},
			wantErr: true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := buildPromoteArgs(tt.dep, tt.in)
			if (err != nil) != tt.wantErr {
				t.Fatalf("buildPromoteArgs() error = %v, wantErr %v", err, tt.wantErr)
			}
			if !tt.wantErr && !slices.Equal(got, tt.want) {
				t.Errorf("buildPromoteArgs() = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestVercelProvider_PromoteReturnsDeployment(t *testing.T) {
	binDir := t.TempDir()
	wsDir := t.TempDir()

	if runtime.GOOS == "windows" {
		script := "@echo off\r\necho %*\r\necho https://promoted-prod.vercel.app\r\n"
		if err := os.WriteFile(filepath.Join(binDir, "vercel.cmd"), []byte(script), 0o644); err != nil {
			t.Fatalf("write stub vercel.cmd: %v", err)
		}
	} else {
		script := "#!/bin/sh\necho \"$*\"\necho https://promoted-prod.vercel.app\n"
		if err := os.WriteFile(filepath.Join(binDir, "vercel"), []byte(script), 0o755); err != nil {
			t.Fatalf("write stub vercel: %v", err)
		}
	}
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	p := &VercelProvider{}
	promoted, err := p.Promote(context.Background(), &deploy.Deployment{
		URL:         "https://old-preview.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_prev123",
	}, deploy.DeployInput{
		WorkspaceRoot: wsDir,
	})
	if err != nil {
		t.Fatalf("Promote failed: %v", err)
	}
	if promoted == nil {
		t.Fatal("expected non-nil promoted deployment")
	}
	if promoted.URL != "https://promoted-prod.vercel.app" {
		t.Errorf("promoted URL = %q, want %q", promoted.URL, "https://promoted-prod.vercel.app")
	}
	if promoted.Provider != "vercel" || promoted.ProviderRef != "dpl_prev123" || promoted.Environment != "production" {
		t.Errorf("unexpected promoted deployment: %+v", promoted)
	}
}

func TestParseVercelPreviews(t *testing.T) {
	output := `Vercel CLI 39.0.0
  Age     Deployment                                   Status      Environment     Duration     Username
  2m      https://app-prev1.vercel.app                 ● Ready     Preview         18s          alice
  3m      https://app-preview-prod.vercel.app          ● Ready     Production      19s          alice
  5m      https://app-prod1.vercel.app                 ● Ready     Production      22s          alice
  9m      https://app-prev1.vercel.app                 ● Ready     Preview         15s          alice
  1h      https://app-prev2.vercel.app                 ● Ready     Preview         20s          alice
`
	got := parseVercelPreviews(output)
	if len(got) != 2 {
		t.Fatalf("expected 2 unique preview deployments, got %d: %+v", len(got), got)
	}
	if got[0].URL != "https://app-prev1.vercel.app" || got[0].Provider != "vercel" || got[0].Environment != "preview" || got[0].ProviderRef != "https://app-prev1.vercel.app" {
		t.Errorf("unexpected preview[0]: %+v", got[0])
	}
	if got[1].URL != "https://app-prev2.vercel.app" {
		t.Errorf("unexpected preview[1]: %+v", got[1])
	}
}
