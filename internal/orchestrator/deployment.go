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
const lastPreviewFile = "last_preview.json"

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

func withDeploymentFileLock(atlasDir, filename string, fn func() error) error {
	if err := os.MkdirAll(atlasDir, 0o755); err != nil {
		return err
	}
	lockPath := filepath.Join(atlasDir, filename+".lock")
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

	return fn()
}

func saveDeploymentRecord(atlasDir, filename, provider string, d *deploy.Deployment) error {
	return withDeploymentFileLock(atlasDir, filename, func() error {
		m := make(map[string]*deploy.Deployment)
		if err := state.LoadJSON(atlasDir, filename, &m); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		if m == nil {
			m = make(map[string]*deploy.Deployment)
		}
		m[provider] = d
		return state.SaveJSON(atlasDir, filename, m)
	})
}

func loadDeploymentRecord(atlasDir, filename, provider string) (*deploy.Deployment, error) {
	m, err := listDeploymentRecords(atlasDir, filename)
	if err != nil {
		return nil, err
	}
	return m[provider], nil
}

func listDeploymentRecords(atlasDir, filename string) (map[string]*deploy.Deployment, error) {
	var m map[string]*deploy.Deployment
	if err := state.LoadJSON(atlasDir, filename, &m); err != nil {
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

func deploymentsMatch(a, b *deploy.Deployment) bool {
	if a == nil || b == nil {
		return false
	}
	return a.ProviderRef == b.ProviderRef &&
		a.URL == b.URL &&
		a.ProjectID == b.ProjectID &&
		a.ServiceID == b.ServiceID &&
		a.Environment == b.Environment &&
		a.DeployedAt.UTC().Equal(b.DeployedAt.UTC())
}

func removeDeploymentRecord(atlasDir, filename, provider string, target *deploy.Deployment) error {
	return withDeploymentFileLock(atlasDir, filename, func() error {
		m := make(map[string]*deploy.Deployment)
		if err := state.LoadJSON(atlasDir, filename, &m); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				return nil
			}
			return err
		}
		if target != nil {
			existing := m[provider]
			if !deploymentsMatch(existing, target) {
				return nil
			}
		}
		delete(m, provider)
		if len(m) == 0 {
			if err := os.Remove(filepath.Join(atlasDir, filename)); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
			return nil
		}
		return state.SaveJSON(atlasDir, filename, m)
	})
}

// SaveLastHealthy persists the last healthy deployment for provider in atlasDir/last_healthy.json.
func SaveLastHealthy(atlasDir, provider string, d *deploy.Deployment) error {
	return saveDeploymentRecord(atlasDir, lastHealthyFile, provider, d)
}

// LoadLastHealthy loads the last healthy deployment for provider from atlasDir/last_healthy.json.
// If the file does not exist, it returns (nil, nil).
func LoadLastHealthy(atlasDir, provider string) (*deploy.Deployment, error) {
	return loadDeploymentRecord(atlasDir, lastHealthyFile, provider)
}

// ListLastHealthy loads all recorded last healthy deployments from atlasDir/last_healthy.json.
// If the file does not exist, it returns an empty map and nil error.
func ListLastHealthy(atlasDir string) (map[string]*deploy.Deployment, error) {
	return listDeploymentRecords(atlasDir, lastHealthyFile)
}

// SaveLastPreview persists the last preview deployment for provider in atlasDir/last_preview.json.
func SaveLastPreview(atlasDir, provider string, d *deploy.Deployment) error {
	return saveDeploymentRecord(atlasDir, lastPreviewFile, provider, d)
}

// LoadLastPreview loads the last preview deployment for provider from atlasDir/last_preview.json.
// If the file does not exist, it returns (nil, nil).
func LoadLastPreview(atlasDir, provider string) (*deploy.Deployment, error) {
	return loadDeploymentRecord(atlasDir, lastPreviewFile, provider)
}

// ListLastPreview loads all recorded last preview deployments from atlasDir/last_preview.json.
// If the file does not exist, it returns an empty map and nil error.
func ListLastPreview(atlasDir string) (map[string]*deploy.Deployment, error) {
	return listDeploymentRecords(atlasDir, lastPreviewFile)
}

// RemoveLastPreview deletes the preview deployment record for provider from atlasDir/last_preview.json.
// If target is non-nil, the record is only deleted if it matches target.
// If no records remain, the file is removed.
func RemoveLastPreview(atlasDir, provider string, target *deploy.Deployment) error {
	return removeDeploymentRecord(atlasDir, lastPreviewFile, provider, target)
}
