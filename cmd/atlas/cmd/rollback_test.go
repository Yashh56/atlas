package cmd

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/orchestrator"
)

func captureStdout(t *testing.T, fn func()) string {
	t.Helper()
	oldStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("os.Pipe: %v", err)
	}
	os.Stdout = w
	defer func() { os.Stdout = oldStdout }()

	fn()

	_ = w.Close()
	os.Stdout = oldStdout
	var buf bytes.Buffer
	_, _ = buf.ReadFrom(r)
	_ = r.Close()
	return buf.String()
}

func resetRollbackFlags() {
	rollbackProviderFlag = ""
	rollbackDirFlag = ""
	rollbackWorkspaceFlag = ""
	rollbackYesFlag = false
	rollbackHealthPathFlag = ""
	rollbackHealthStatusFlag = nil
	rollbackHealthTimeoutFlag = 0
	jsonFlag = false
	pathFlag = ""
	dirFlag = ""
	workspaceFlag = ""
}

func TestRollbackCmd_Registered(t *testing.T) {
	found, _, err := rootCmd.Find([]string{"rollback"})
	if err != nil {
		t.Fatalf("expected rollback command to be registered, got error: %v", err)
	}
	if found == nil || found.Name() != "rollback" {
		t.Fatalf("expected rollback command, got %v", found)
	}
}

func TestRollbackCmd_NonInteractiveWithoutYesErrors(t *testing.T) {
	wsRoot := t.TempDir()
	atlasDir := filepath.Join(wsRoot, ".atlas")
	if err := orchestrator.SaveLastHealthy(atlasDir, "vercel", &deploy.Deployment{
		URL:         "https://example.vercel.app",
		Provider:    "vercel",
		ProviderRef: "dpl_1",
		DeployedAt:  time.Now().UTC(),
	}); err != nil {
		t.Fatalf("SaveLastHealthy: %v", err)
	}

	origJSON := jsonFlag
	defer func() {
		resetRollbackFlags()
		jsonFlag = origJSON
	}()
	resetRollbackFlags()

	buf := new(bytes.Buffer)
	rootCmd.SetOut(buf)
	rootCmd.SetErr(buf)
	rootCmd.SetArgs([]string{"rollback", wsRoot, "--provider", "vercel"})

	err := rootCmd.Execute()
	if err == nil {
		t.Fatal("expected error when running rollback non-interactively without --yes")
	}
	if !strings.Contains(err.Error(), "--yes") {
		t.Errorf("expected --yes error, got: %v", err)
	}
}

func TestRollbackCmd_JSONModeWithYes_NoHealthyDeployment(t *testing.T) {
	wsRoot := t.TempDir()

	origJSON := jsonFlag
	defer func() {
		resetRollbackFlags()
		jsonFlag = origJSON
	}()
	resetRollbackFlags()

	capture := captureStdout(t, func() {
		buf := new(bytes.Buffer)
		rootCmd.SetOut(buf)
		rootCmd.SetErr(buf)
		rootCmd.SetArgs([]string{"rollback", wsRoot, "--provider", "vercel", "--yes", "--json"})
		err := rootCmd.Execute()
		if err == nil {
			t.Fatal("expected error when no healthy deployment exists")
		}
	})

	var summary orchestrator.RollbackSummary
	if err := json.Unmarshal([]byte(capture), &summary); err != nil {
		t.Fatalf("expected valid RollbackSummary JSON on stdout, got %v (raw: %s)", err, capture)
	}
	if summary.Success {
		t.Errorf("expected Success=false, got true")
	}
	if !strings.Contains(summary.Error, "no healthy deployments recorded") {
		t.Errorf("unexpected summary error: %q", summary.Error)
	}
}

func TestRollbackCmd_LoadsWorkspaceDotEnv(t *testing.T) {
	wsRoot := t.TempDir()
	const envKey = "ATLAS_TEST_ROLLBACK_DOTENV"
	const envVal = "loaded_from_workspace_dotenv"

	if err := os.WriteFile(filepath.Join(wsRoot, ".env"), []byte(envKey+"="+envVal+"\n"), 0o644); err != nil {
		t.Fatalf("write .env: %v", err)
	}
	_ = os.Unsetenv(envKey)
	defer os.Unsetenv(envKey)

	origJSON := jsonFlag
	defer func() {
		resetRollbackFlags()
		jsonFlag = origJSON
	}()
	resetRollbackFlags()

	_ = captureStdout(t, func() {
		buf := new(bytes.Buffer)
		rootCmd.SetOut(buf)
		rootCmd.SetErr(buf)
		rootCmd.SetArgs([]string{"rollback", wsRoot, "--provider", "vercel", "--yes", "--json"})
		_ = rootCmd.Execute()
	})

	if got := os.Getenv(envKey); got != envVal {
		t.Errorf("expected %s=%q from workspace .env, got %q", envKey, envVal, got)
	}
}
