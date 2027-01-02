package deploy

import (
	"context"
	"io"
	"time"
)

type DeployInput struct {
	WorkspaceRoot  string
	SessionDir     string // directory of the current session state
	Environment    string // "production" for now
	OutputDir      string // manual output dir override from CLI
	Token          string // resolved provider token, if any
	ProgressWriter io.Writer
}

// Deployment holds the result of a successful deployment.
type Deployment struct {
	URL           string
	Provider      string
	ProviderRef   string // opaque reference used for rollback (e.g., deploy ID, commit SHA, or URL)
	SiteID        string `json:"site_id,omitempty"`
	ServiceID     string `json:"service_id,omitempty"`
	ProjectID     string `json:"project_id,omitempty"`
	Environment   string `json:"environment,omitempty"`
	DeployedAt    time.Time
	WorkspaceRoot string
}

// Provider is the interface for all deployment platforms.
type Provider interface {
	Name() string
	Deploy(ctx context.Context, in DeployInput) (*Deployment, error)
	HealthCheck(ctx context.Context, d *Deployment) error
	Rollback(ctx context.Context, to *Deployment, in DeployInput) error
}

type LogStreamer interface {
	Logs(ctx context.Context, d *Deployment, w io.Writer, follow bool) error
}

// PreviewDeleter is implemented by providers that can delete a preview deployment.
type PreviewDeleter interface {
	DeletePreview(ctx context.Context, d *Deployment, in DeployInput) error
}

// EnvKeyLister returns configured environment variable KEY NAMES (never values).
type EnvKeyLister interface {
	ListEnvKeys(ctx context.Context, in DeployInput) ([]string, error)
}

// Promoter promotes an existing tested preview deployment to production.
type Promoter interface {
	Promote(ctx context.Context, d *Deployment, in DeployInput) (*Deployment, error)
}

// PreviewLister returns live preview deployments known to the provider.
type PreviewLister interface {
	ListPreviews(ctx context.Context, in DeployInput) ([]*Deployment, error)
}
