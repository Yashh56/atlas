package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// ProjectConfig represents declarative per-project configuration loaded from
// atlas.yaml or atlas.yml in the workspace root.
type ProjectConfig struct {
	Provider     string                   `yaml:"provider"`
	Action       string                   `yaml:"action"`
	Environment  string                   `yaml:"environment,omitempty"`
	Model        string                   `yaml:"model"`
	Agent        string                   `yaml:"agent,omitempty"`
	AllowDirty   *bool                    `yaml:"allow_dirty"`
	StrictEnv    *bool                    `yaml:"strict_env"`
	AutoRollback *bool                    `yaml:"auto_rollback"`
	Build        ProjectBuildConfig       `yaml:"build"`
	Test         ProjectTestConfig        `yaml:"test"`
	HealthCheck  ProjectHealthCheckConfig `yaml:"health_check"`
}

// ProjectBuildConfig configures custom build behavior.
type ProjectBuildConfig struct {
	Command   string `yaml:"command"`
	OutputDir string `yaml:"output_dir"`
}

// ProjectTestConfig configures custom test behavior.
type ProjectTestConfig struct {
	Command string `yaml:"command"`
}

// ProjectHealthCheckConfig configures post-deployment HTTP health checks.
type ProjectHealthCheckConfig struct {
	Path    string `yaml:"path"`
	Status  []int  `yaml:"status"`
	Timeout string `yaml:"timeout"`
}

// ParsedTimeout parses the configured Timeout string into a time.Duration.
// Returns 0 if Timeout is empty or invalid.
func (h ProjectHealthCheckConfig) ParsedTimeout() time.Duration {
	if strings.TrimSpace(h.Timeout) == "" {
		return 0
	}
	d, err := time.ParseDuration(strings.TrimSpace(h.Timeout))
	if err != nil {
		return 0
	}
	return d
}

// LoadProject looks for atlas.yaml then atlas.yml in workspaceRoot.
// If neither file exists, it returns (nil, nil).
func LoadProject(workspaceRoot string) (*ProjectConfig, error) {
	candidates := []string{"atlas.yaml", "atlas.yml"}
	var configPath string
	for _, name := range candidates {
		p := filepath.Join(workspaceRoot, name)
		info, err := os.Stat(p)
		if err == nil && !info.IsDir() {
			configPath = p
			break
		}
		if err != nil && !os.IsNotExist(err) {
			return nil, fmt.Errorf("checking %s: %w", p, err)
		}
	}

	if configPath == "" {
		return nil, nil
	}

	data, err := os.ReadFile(configPath)
	if err != nil {
		return nil, fmt.Errorf("reading %s: %w", configPath, err)
	}

	var cfg ProjectConfig
	if err := yaml.Unmarshal(data, &cfg); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", configPath, err)
	}

	if err := cfg.validate(configPath); err != nil {
		return nil, err
	}
	cfg.Action = strings.TrimSpace(cfg.Action)
	cfg.Environment = strings.ToLower(strings.TrimSpace(cfg.Environment))
	cfg.Agent = strings.ToLower(strings.TrimSpace(cfg.Agent))

	return &cfg, nil
}

func (c *ProjectConfig) validate(path string) error {
	if a := strings.TrimSpace(c.Action); a != "" {
		switch a {
		case "build", "test", "deploy", "test-and-deploy":
		default:
			return fmt.Errorf("invalid action %q in %s: must be one of build, test, deploy, test-and-deploy", c.Action, path)
		}
	}

	if env := strings.ToLower(strings.TrimSpace(c.Environment)); env != "" {
		switch env {
		case "preview", "production":
		default:
			return fmt.Errorf("invalid environment %q in %s: must be one of preview, production", c.Environment, path)
		}
	}

	if ag := strings.ToLower(strings.TrimSpace(c.Agent)); ag != "" {
		switch ag {
		case "claude", "codex", "agy":
		default:
			return fmt.Errorf("invalid agent %q in %s: must be one of claude, codex, agy", c.Agent, path)
		}
	}

	if t := strings.TrimSpace(c.HealthCheck.Timeout); t != "" {
		d, err := time.ParseDuration(t)
		if err != nil {
			return fmt.Errorf("invalid health_check.timeout %q in %s: %w", c.HealthCheck.Timeout, path, err)
		}
		if d <= 0 {
			return fmt.Errorf("invalid health_check.timeout %q in %s: duration must be greater than 0", c.HealthCheck.Timeout, path)
		}
	}

	for _, code := range c.HealthCheck.Status {
		if code < 100 || code > 599 {
			return fmt.Errorf("invalid health_check.status %d in %s: HTTP status code must be between 100 and 599", code, path)
		}
	}

	return nil
}
