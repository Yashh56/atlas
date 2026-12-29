package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestLoadProject_ValidAtlasYAML(t *testing.T) {
	dir := t.TempDir()
	content := `
provider: vercel
action: test-and-deploy
model: anthropic
allow_dirty: true
strict_env: false
auto_rollback: true
build:
  command: npm run build:prod
  output_dir: dist
test:
  command: npm run test:ci
health_check:
  path: /api/health
  status: [200, 204]
  timeout: 15s
`
	if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadProject(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg == nil {
		t.Fatal("expected non-nil ProjectConfig")
	}

	if cfg.Provider != "vercel" {
		t.Errorf("Provider = %q, want %q", cfg.Provider, "vercel")
	}
	if cfg.Action != "test-and-deploy" {
		t.Errorf("Action = %q, want %q", cfg.Action, "test-and-deploy")
	}
	if cfg.Model != "anthropic" {
		t.Errorf("Model = %q, want %q", cfg.Model, "anthropic")
	}
	if cfg.AllowDirty == nil || !*cfg.AllowDirty {
		t.Errorf("AllowDirty = %v, want true", cfg.AllowDirty)
	}
	if cfg.StrictEnv == nil || *cfg.StrictEnv {
		t.Errorf("StrictEnv = %v, want false", cfg.StrictEnv)
	}
	if cfg.AutoRollback == nil || !*cfg.AutoRollback {
		t.Errorf("AutoRollback = %v, want true", cfg.AutoRollback)
	}
	if cfg.Build.Command != "npm run build:prod" {
		t.Errorf("Build.Command = %q, want %q", cfg.Build.Command, "npm run build:prod")
	}
	if cfg.Build.OutputDir != "dist" {
		t.Errorf("Build.OutputDir = %q, want %q", cfg.Build.OutputDir, "dist")
	}
	if cfg.Test.Command != "npm run test:ci" {
		t.Errorf("Test.Command = %q, want %q", cfg.Test.Command, "npm run test:ci")
	}
	if cfg.HealthCheck.Path != "/api/health" {
		t.Errorf("HealthCheck.Path = %q, want %q", cfg.HealthCheck.Path, "/api/health")
	}
	if len(cfg.HealthCheck.Status) != 2 || cfg.HealthCheck.Status[0] != 200 || cfg.HealthCheck.Status[1] != 204 {
		t.Errorf("HealthCheck.Status = %v, want [200 204]", cfg.HealthCheck.Status)
	}
	if cfg.HealthCheck.ParsedTimeout() != 15*time.Second {
		t.Errorf("HealthCheck.ParsedTimeout() = %v, want 15s", cfg.HealthCheck.ParsedTimeout())
	}
}

func TestLoadProject_YMLFallbackAndPrecedence(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "atlas.yml"), []byte("provider: render\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadProject(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg == nil || cfg.Provider != "render" {
		t.Fatalf("expected provider=render from atlas.yml, got %+v", cfg)
	}

	// atlas.yaml takes precedence over atlas.yml when both exist.
	if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte("provider: netlify\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadProject(dir)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if cfg == nil || cfg.Provider != "netlify" {
		t.Fatalf("expected provider=netlify from atlas.yaml, got %+v", cfg)
	}
}

func TestLoadProject_MissingFile(t *testing.T) {
	dir := t.TempDir()
	cfg, err := LoadProject(dir)
	if err != nil {
		t.Fatalf("expected nil error for missing file, got %v", err)
	}
	if cfg != nil {
		t.Fatalf("expected nil config for missing file, got %+v", cfg)
	}
}

func TestLoadProject_MalformedYAML(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte("provider: [unclosed\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg, err := LoadProject(dir)
	if err == nil {
		t.Fatal("expected error for malformed YAML, got nil")
	}
	if cfg != nil {
		t.Fatalf("expected nil config on error, got %+v", cfg)
	}
}

func TestLoadProject_InvalidDuration(t *testing.T) {
	cases := []struct {
		name    string
		timeout string
	}{
		{name: "unparseable", timeout: "not-a-duration"},
		{name: "zero", timeout: "0s"},
		{name: "negative", timeout: "-5s"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			content := "health_check:\n  timeout: " + tc.timeout + "\n"
			if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			_, err := LoadProject(dir)
			if err == nil {
				t.Fatalf("expected error for timeout %q, got nil", tc.timeout)
			}
			if !strings.Contains(err.Error(), "health_check.timeout") {
				t.Errorf("expected error mentioning health_check.timeout, got: %v", err)
			}
		})
	}
}

func TestLoadProject_InvalidStatusCodes(t *testing.T) {
	cases := []struct {
		name   string
		status string
	}{
		{name: "below 100", status: "[99]"},
		{name: "above 599", status: "[200, 600]"},
		{name: "negative", status: "[-1]"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			content := "health_check:\n  status: " + tc.status + "\n"
			if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			_, err := LoadProject(dir)
			if err == nil {
				t.Fatalf("expected error for status %s, got nil", tc.status)
			}
			if !strings.Contains(err.Error(), "health_check.status") {
				t.Errorf("expected error mentioning health_check.status, got: %v", err)
			}
		})
	}
}

func TestLoadProject_ActionValidation(t *testing.T) {
	validActions := []string{"", "build", "test", "deploy", "test-and-deploy"}
	for _, action := range validActions {
		name := action
		if name == "" {
			name = "empty"
		}
		t.Run("valid_"+name, func(t *testing.T) {
			dir := t.TempDir()
			content := "provider: vercel\n"
			if action != "" {
				content += "action: " + action + "\n"
			}
			if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			cfg, err := LoadProject(dir)
			if err != nil {
				t.Fatalf("expected valid action %q to succeed, got error: %v", action, err)
			}
			if cfg.Action != action {
				t.Errorf("Action = %q, want %q", cfg.Action, action)
			}
		})
	}

	t.Run("trims_whitespace", func(t *testing.T) {
		dir := t.TempDir()
		content := "action: \"  deploy  \"\n"
		if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		cfg, err := LoadProject(dir)
		if err != nil {
			t.Fatalf("expected valid padded action to succeed, got error: %v", err)
		}
		if cfg.Action != "deploy" {
			t.Errorf("Action = %q, want %q", cfg.Action, "deploy")
		}
	})

	invalidActions := []string{"invalid", "DEPLOY", "ship"}
	for _, action := range invalidActions {
		t.Run("invalid_"+action, func(t *testing.T) {
			dir := t.TempDir()
			content := "action: " + action + "\n"
			if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			_, err := LoadProject(dir)
			if err == nil {
				t.Fatalf("expected error for invalid action %q, got nil", action)
			}
			if !strings.Contains(err.Error(), "invalid action") {
				t.Errorf("expected error mentioning invalid action, got: %v", err)
			}
		})
	}
}

func TestLoadProject_AgentValidation(t *testing.T) {
	validAgents := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "claude", want: "claude"},
		{in: "codex", want: "codex"},
		{in: "agy", want: "agy"},
		{in: " CLAUDE ", want: "claude"},
		{in: "Agy", want: "agy"},
	}

	for _, tc := range validAgents {
		name := tc.in
		if name == "" {
			name = "empty"
		}
		t.Run("valid_"+name, func(t *testing.T) {
			dir := t.TempDir()
			content := "provider: vercel\n"
			if tc.in != "" {
				content += "agent: \"" + tc.in + "\"\n"
			}
			if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			cfg, err := LoadProject(dir)
			if err != nil {
				t.Fatalf("expected valid agent %q to succeed, got error: %v", tc.in, err)
			}
			if cfg.Agent != tc.want {
				t.Errorf("Agent = %q, want %q", cfg.Agent, tc.want)
			}
		})
	}

	invalidAgents := []string{"openai", "cursor", "invalid"}
	for _, agent := range invalidAgents {
		t.Run("invalid_"+agent, func(t *testing.T) {
			dir := t.TempDir()
			content := "agent: " + agent + "\n"
			if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			_, err := LoadProject(dir)
			if err == nil {
				t.Fatalf("expected error for invalid agent %q, got nil", agent)
			}
			if !strings.Contains(err.Error(), "invalid agent") {
				t.Errorf("expected error mentioning invalid agent, got: %v", err)
			}
		})
	}
}

func TestLoadProject_EnvironmentValidation(t *testing.T) {
	validEnvs := []struct {
		in   string
		want string
	}{
		{in: "", want: ""},
		{in: "preview", want: "preview"},
		{in: "production", want: "production"},
		{in: "PRODUCTION", want: "production"},
		{in: "  Preview  ", want: "preview"},
	}

	for _, tc := range validEnvs {
		name := tc.in
		if name == "" {
			name = "empty"
		}
		t.Run("valid_"+name, func(t *testing.T) {
			dir := t.TempDir()
			content := "provider: vercel\n"
			if tc.in != "" {
				content += "environment: \"" + tc.in + "\"\n"
			}
			if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}

			cfg, err := LoadProject(dir)
			if err != nil {
				t.Fatalf("expected valid environment %q to succeed, got error: %v", tc.in, err)
			}
			if cfg.Environment != tc.want {
				t.Errorf("Environment = %q, want %q", cfg.Environment, tc.want)
			}
		})
	}

	t.Run("invalid_staging", func(t *testing.T) {
		dir := t.TempDir()
		content := "environment: staging\n"
		if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}

		_, err := LoadProject(dir)
		if err == nil {
			t.Fatal("expected error for invalid environment \"staging\", got nil")
		}
		if !strings.Contains(err.Error(), "invalid environment") {
			t.Errorf("expected error mentioning invalid environment, got: %v", err)
		}
	})
}
