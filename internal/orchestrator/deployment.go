package orchestrator

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/state"
)

// ApprovalInfo tracks manual approval state.
type ApprovalInfo struct {
	Required   bool       `json:"required"`
	ApprovedBy *string    `json:"approved_by"`
	ApprovedAt *time.Time `json:"approved_at"`
}

// HealthCheckInfo tracks health-check state (not executed until Week 4+).
type HealthCheckInfo struct {
	URL            *string `json:"url"`
	ExpectedStatus int     `json:"expected_status"`
	Attempts       int     `json:"attempts"`
	MaxAttempts    int     `json:"max_attempts"`
}

// DeploymentState is created at session creation time. Owned by orchestrator.
type DeploymentState struct {
	Provider              string          `json:"provider"`
	Environment           string          `json:"environment"`
	DeploymentURL         *string         `json:"deployment_url"`
	PreviousDeploymentURL *string         `json:"previous_deployment_url"`
	RollbackAvailable     bool            `json:"rollback_available"`
	Approval              ApprovalInfo    `json:"approval"`
	HealthCheck           HealthCheckInfo `json:"health_check"`
	LastHealthyDeployment *deploy.Deployment `json:"last_healthy_deployment"`
}

const deploymentFile = "deployment.json"
const lastHealthyFile = "last_healthy.json"

// NewDeployment returns a DeploymentState with sane defaults for the given
// provider. The provider is the only value written this week.
func NewDeployment(provider string) *DeploymentState {
	return &DeploymentState{
		Provider:          provider,
		Environment:       "production",
		RollbackAvailable: false,
		Approval: ApprovalInfo{
			Required: true,
		},
		HealthCheck: HealthCheckInfo{
			ExpectedStatus: 200,
			Attempts:       0,
			MaxAttempts:    3,
		},
	}
}

// SaveDeployment atomically writes the deployment state to dir/deployment.json.
func SaveDeployment(dir string, d *DeploymentState) error {
	return state.SaveJSON(dir, deploymentFile, d)
}

// LoadDeployment reads deployment.json from dir.
func LoadDeployment(dir string) (*DeploymentState, error) {
	var d DeploymentState
	if err := state.LoadJSON(dir, deploymentFile, &d); err != nil {
		return nil, err
	}
	return &d, nil
}

// SaveLastHealthy persists the last healthy deployment for provider in atlasDir/last_healthy.json.
func SaveLastHealthy(atlasDir, provider string, d *deploy.Deployment) error {
	if err := os.MkdirAll(atlasDir, 0o755); err != nil {
		return err
	}
	lockPath := filepath.Join(atlasDir, "last_healthy.json.lock")
	var lockFile *os.File
	var err error
	const maxAttempts = 50
	for i := 0; i < maxAttempts; i++ {
		lockFile, err = os.OpenFile(lockPath, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			break
		}
		if !errors.Is(err, os.ErrExist) {
			return err
		}
		if info, statErr := os.Stat(lockPath); statErr == nil && time.Since(info.ModTime()) > 10*time.Second {
			_ = os.Remove(lockPath)
			continue
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		return fmt.Errorf("timed out waiting for lock %s: %w", lockPath, err)
	}
	defer func() {
		_ = lockFile.Close()
		_ = os.Remove(lockPath)
	}()

	m := make(map[string]*deploy.Deployment)
	if err := state.LoadJSON(atlasDir, lastHealthyFile, &m); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if m == nil {
		m = make(map[string]*deploy.Deployment)
	}
	m[provider] = d
	return state.SaveJSON(atlasDir, lastHealthyFile, m)
}

// LoadLastHealthy loads the last healthy deployment for provider from atlasDir/last_healthy.json.
// If the file does not exist, it returns (nil, nil).
func LoadLastHealthy(atlasDir, provider string) (*deploy.Deployment, error) {
	m, err := ListLastHealthy(atlasDir)
	if err != nil {
		return nil, err
	}
	return m[provider], nil
}

// ListLastHealthy loads all recorded last healthy deployments from atlasDir/last_healthy.json.
// If the file does not exist, it returns an empty map and nil error.
func ListLastHealthy(atlasDir string) (map[string]*deploy.Deployment, error) {
	var m map[string]*deploy.Deployment
	if err := state.LoadJSON(atlasDir, lastHealthyFile, &m); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return map[string]*deploy.Deployment{}, nil
		}
		return nil, err
	}
	if m == nil {
		return map[string]*deploy.Deployment{}, nil
	}
	return m, nil
}
