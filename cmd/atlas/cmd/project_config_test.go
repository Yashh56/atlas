package cmd

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/config"
	"github.com/spf13/cobra"
)

func boolPtr(b bool) *bool { return &b }

func TestHealthCheckFlagsRegistration(t *testing.T) {
	for _, f := range []string{"health-path", "health-status", "health-timeout"} {
		if rootCmd.Flags().Lookup(f) == nil {
			t.Errorf("expected flag --%s to be registered on rootCmd", f)
		}
	}
}

func TestApplyProjectConfig_DefaultsAndFlagPrecedence(t *testing.T) {
	origProvider := deployProvider
	origAction := deployAction
	origModel := deployModel
	origAllowDirty := deployAllowDirty
	origStrictEnv := strictEnvFlag
	origAutoRollback := autoRollbackFlag
	origOutputDir := outputDirFlag
	origHealthPath := healthPathFlag
	origHealthStatus := healthStatusFlag
	origHealthTimeout := healthTimeoutFlag
	defer func() {
		deployProvider = origProvider
		deployAction = origAction
		deployModel = origModel
		deployAllowDirty = origAllowDirty
		strictEnvFlag = origStrictEnv
		autoRollbackFlag = origAutoRollback
		outputDirFlag = origOutputDir
		healthPathFlag = origHealthPath
		healthStatusFlag = origHealthStatus
		healthTimeoutFlag = origHealthTimeout
	}()

	proj := &config.ProjectConfig{
		Provider:     "vercel",
		Action:       "test-and-deploy",
		Model:        "anthropic",
		AllowDirty:   boolPtr(true),
		StrictEnv:    boolPtr(true),
		AutoRollback: boolPtr(true),
		Build: config.ProjectBuildConfig{
			Command:   "npm run build:custom",
			OutputDir: "dist",
		},
		Test: config.ProjectTestConfig{
			Command: "npm run test:custom",
		},
		HealthCheck: config.ProjectHealthCheckConfig{
			Path:    "/healthz",
			Status:  []int{200, 204},
			Timeout: "12s",
		},
	}

	newTestCmd := func() *cobra.Command {
		c := &cobra.Command{Use: "test"}
		c.Flags().StringVar(&deployProvider, "provider", "", "")
		c.Flags().StringVar(&deployAction, "action", "", "")
		c.Flags().StringVar(&deployModel, "model", "", "")
		c.Flags().BoolVar(&deployAllowDirty, "allow-dirty", false, "")
		c.Flags().BoolVar(&strictEnvFlag, "strict-env", false, "")
		c.Flags().BoolVar(&autoRollbackFlag, "auto-rollback-on-unhealthy", false, "")
		c.Flags().StringVar(&outputDirFlag, "output-dir", "", "")
		c.Flags().StringVar(&healthPathFlag, "health-path", "", "")
		c.Flags().IntSliceVar(&healthStatusFlag, "health-status", nil, "")
		c.Flags().DurationVar(&healthTimeoutFlag, "health-timeout", 0, "")
		return c
	}

	t.Run("atlas.yaml populates unset flags", func(t *testing.T) {
		deployProvider = ""
		deployAction = ""
		deployModel = ""
		deployAllowDirty = false
		strictEnvFlag = false
		autoRollbackFlag = false
		outputDirFlag = ""
		healthPathFlag = ""
		healthStatusFlag = nil
		healthTimeoutFlag = 0

		c := newTestCmd()
		buildCmd, testCmd := applyProjectConfig(c, proj)

		if deployProvider != "vercel" || deployAction != "test-and-deploy" || deployModel != "anthropic" {
			t.Errorf("got provider=%q action=%q model=%q", deployProvider, deployAction, deployModel)
		}
		if !deployAllowDirty || !strictEnvFlag || !autoRollbackFlag {
			t.Errorf("got allowDirty=%v strictEnv=%v autoRollback=%v, want all true", deployAllowDirty, strictEnvFlag, autoRollbackFlag)
		}
		if outputDirFlag != "dist" {
			t.Errorf("outputDirFlag = %q, want dist", outputDirFlag)
		}
		if healthPathFlag != "/healthz" {
			t.Errorf("healthPathFlag = %q, want /healthz", healthPathFlag)
		}
		if !reflect.DeepEqual(healthStatusFlag, []int{200, 204}) {
			t.Errorf("healthStatusFlag = %v, want [200 204]", healthStatusFlag)
		}
		if healthTimeoutFlag != 12*time.Second {
			t.Errorf("healthTimeoutFlag = %v, want 12s", healthTimeoutFlag)
		}
		if buildCmd != "npm run build:custom" {
			t.Errorf("buildCmd = %q, want npm run build:custom", buildCmd)
		}
		if testCmd != "npm run test:custom" {
			t.Errorf("testCmd = %q, want npm run test:custom", testCmd)
		}
	})

	t.Run("explicit CLI flags override atlas.yaml", func(t *testing.T) {
		deployProvider = ""
		deployAction = ""
		deployModel = ""
		deployAllowDirty = false
		strictEnvFlag = false
		autoRollbackFlag = false
		outputDirFlag = ""
		healthPathFlag = ""
		healthStatusFlag = nil
		healthTimeoutFlag = 0

		c := newTestCmd()
		if err := c.ParseFlags([]string{
			"--provider", "render",
			"--action", "build",
			"--model", "openai",
			"--allow-dirty=false",
			"--output-dir", "out",
			"--health-path", "/ready",
			"--health-status", "202",
			"--health-timeout", "5s",
		}); err != nil {
			t.Fatalf("ParseFlags: %v", err)
		}

		applyProjectConfig(c, proj)

		if deployProvider != "render" {
			t.Errorf("deployProvider = %q, want render", deployProvider)
		}
		if deployAction != "build" {
			t.Errorf("deployAction = %q, want build", deployAction)
		}
		if deployModel != "openai" {
			t.Errorf("deployModel = %q, want openai", deployModel)
		}
		if deployAllowDirty {
			t.Errorf("deployAllowDirty = true, want false (explicit flag override)")
		}
		if outputDirFlag != "out" {
			t.Errorf("outputDirFlag = %q, want out", outputDirFlag)
		}
		if healthPathFlag != "/ready" {
			t.Errorf("healthPathFlag = %q, want /ready", healthPathFlag)
		}
		if !reflect.DeepEqual(healthStatusFlag, []int{202}) {
			t.Errorf("healthStatusFlag = %v, want [202]", healthStatusFlag)
		}
		if healthTimeoutFlag != 5*time.Second {
			t.Errorf("healthTimeoutFlag = %v, want 5s", healthTimeoutFlag)
		}
	})
}

func resetRootCmdFlags(t *testing.T) {
	t.Helper()
	flagNames := []string{
		"model",
		"action",
		"provider",
		"output-dir",
		"allow-dirty",
		"strict-env",
		"auto-rollback-on-unhealthy",
		"health-path",
		"health-status",
		"health-timeout",
		"yes",
		"non-interactive",
		"path",
	}
	for _, name := range flagNames {
		if f := rootCmd.Flags().Lookup(name); f != nil {
			f.Changed = false
		}
	}
	deployModel = ""
	deployAction = ""
	deployProvider = ""
	outputDirFlag = ""
	deployAllowDirty = false
	strictEnvFlag = false
	autoRollbackFlag = false
	healthPathFlag = ""
	healthStatusFlag = nil
	healthTimeoutFlag = 0
	nonInteractiveFlag = false
	pathFlag = ""
}

func TestRunPipeline_AtlasYAMLValidationAndNonInteractive(t *testing.T) {
	t.Cleanup(func() {
		resetRootCmdFlags(t)
	})

	t.Run("invalid atlas.yaml fails fast", func(t *testing.T) {
		resetRootCmdFlags(t)
		dir := t.TempDir()
		if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte("health_check:\n  status: [999]\n"), 0o644); err != nil {
			t.Fatal(err)
		}

		rootCmd.SetArgs([]string{"--path", dir, "--yes"})
		rootCmd.SetOut(new(bytes.Buffer))
		rootCmd.SetErr(new(bytes.Buffer))

		err := rootCmd.Execute()
		if err == nil {
			t.Fatal("expected error for invalid atlas.yaml, got nil")
		}
		if !strings.Contains(err.Error(), "health_check.status") {
			t.Errorf("expected health_check.status error, got: %v", err)
		}
	})

	t.Run("atlas.yaml satisfies non-interactive required flags", func(t *testing.T) {
		resetRootCmdFlags(t)
		dir := t.TempDir()
		// Use an unknown provider so we can assert it passed the non-interactive
		// missing-flag checks and reached provider validation.
		yamlContent := "model: openai\naction: deploy\nprovider: custom-invalid\n"
		if err := os.WriteFile(filepath.Join(dir, "atlas.yaml"), []byte(yamlContent), 0o644); err != nil {
			t.Fatal(err)
		}

		rootCmd.SetArgs([]string{"--path", dir, "--yes"})
		rootCmd.SetOut(new(bytes.Buffer))
		rootCmd.SetErr(new(bytes.Buffer))

		err := rootCmd.Execute()
		if err == nil {
			t.Fatal("expected provider validation error, got nil")
		}
		if !strings.Contains(err.Error(), `unknown provider "custom-invalid"`) {
			t.Errorf("expected unknown provider error (proving atlas.yaml satisfied --model/--action/--provider), got: %v", err)
		}
	})

	t.Run("invalid --health-status fails before orchestrator.Run", func(t *testing.T) {
		resetRootCmdFlags(t)
		dir := t.TempDir()

		rootCmd.SetArgs([]string{
			"--path", dir,
			"--yes",
			"--model", "openai",
			"--action", "build",
			"--health-status", "999",
		})
		rootCmd.SetOut(new(bytes.Buffer))
		rootCmd.SetErr(new(bytes.Buffer))

		err := rootCmd.Execute()
		if err == nil {
			t.Fatal("expected error for invalid --health-status 999, got nil")
		}
		if !strings.Contains(err.Error(), "health-status") {
			t.Errorf("expected --health-status validation error, got: %v", err)
		}
	})

	t.Run("negative --health-timeout fails before orchestrator.Run", func(t *testing.T) {
		resetRootCmdFlags(t)
		dir := t.TempDir()

		rootCmd.SetArgs([]string{
			"--path", dir,
			"--yes",
			"--model", "openai",
			"--action", "build",
			"--health-timeout", "-5s",
		})
		rootCmd.SetOut(new(bytes.Buffer))
		rootCmd.SetErr(new(bytes.Buffer))

		err := rootCmd.Execute()
		if err == nil {
			t.Fatal("expected error for negative --health-timeout, got nil")
		}
		if !strings.Contains(err.Error(), "health-timeout") {
			t.Errorf("expected --health-timeout validation error, got: %v", err)
		}
	})
}
