package vercel

import (
	"slices"
	"testing"

	"github.com/Yashh56/atlas/internal/deploy"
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
}

func TestParseVercelEnvKeys_KeysOnlySortedDeduped(t *testing.T) {
	tabular := `Vercel CLI 39.0.0
 name               value               environments        created
 STRIPE_KEY         sk_live_SECRET123   Production          2d ago
 DATABASE_URL       postgres://pw       Production, Preview 5d ago
 STRIPE_KEY         sk_prev_SECRET456   Preview             1d ago
 lowercase_header   ignored             Production          1d ago
`
	got := parseVercelEnvKeys(tabular)
	want := []string{"DATABASE_URL", "STRIPE_KEY"}
	if !slices.Equal(got, want) {
		t.Errorf("parseVercelEnvKeys(tabular) = %v, want %v", got, want)
	}

	jsonOut := `{"Z_KEY":"super_secret_z","A_KEY":"super_secret_a","bad_key":"ignored"}`
	gotJSON := parseVercelEnvKeys(jsonOut)
	wantJSON := []string{"A_KEY", "Z_KEY"}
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
			want: []string{"promote", "dpl_abc", "--yes", "--cwd", "/tmp/app", "--token", "tok_1"},
		},
		{
			name: "falls back to URL",
			dep:  &deploy.Deployment{URL: "https://prev.vercel.app"},
			in:   deploy.DeployInput{WorkspaceRoot: "/tmp/app"},
			want: []string{"promote", "https://prev.vercel.app", "--yes", "--cwd", "/tmp/app"},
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

func TestParseVercelPreviews(t *testing.T) {
	output := `Vercel CLI 39.0.0
  Age     Deployment                                   Status      Environment     Duration     Username
  2m      https://app-prev1.vercel.app                 ● Ready     Preview         18s          alice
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
