package netlify

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/build"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/state"
)

// NetlifyProvider implements Provider for Netlify.
type NetlifyProvider struct {
	Runner deploy.CommandRunner
}

func (n *NetlifyProvider) runner() deploy.CommandRunner {
	if n.Runner == nil {
		return deploy.OSCommandRunner{}
	}
	return n.Runner
}

func (n *NetlifyProvider) Name() string { return "netlify" }

type projectData struct {
	Framework      *string `json:"framework,omitempty"`
	PackageManager *string `json:"package_manager,omitempty"`
	NetlifySiteID  string  `json:"netlify_site_id,omitempty"`
}

func (n *NetlifyProvider) Deploy(ctx context.Context, in deploy.DeployInput) (*deploy.Deployment, error) {
	var proj projectData
	if err := state.LoadJSON(in.SessionDir, "project.json", &proj); err != nil {
		return nil, fmt.Errorf("failed to load project state: %w", err)
	}

	outDir := in.OutputDir
	if outDir == "" {
		if _, err := os.Stat(filepath.Join(in.WorkspaceRoot, "netlify.toml")); os.IsNotExist(err) {
			fw := ""
			if proj.Framework != nil {
				fw = *proj.Framework
			}
			pm := ""
			if proj.PackageManager != nil {
				pm = *proj.PackageManager
			}

			resolved, err := build.ResolvePublishDir(fw, pm, in.WorkspaceRoot)
			if err != nil {
				return nil, err
			}
			outDir = resolved
		}
	}

	// Resolve the site ID
	siteID := proj.NetlifySiteID
	if siteID == "" {
		newID, err := resolveNetlifySite(ctx, n.runner(), in.WorkspaceRoot, in.Token)
		if err != nil {
			return nil, fmt.Errorf("failed to resolve netlify site: %w", err)
		}
		siteID = newID
		proj.NetlifySiteID = siteID

		_ = state.SaveJSON(in.SessionDir, "project.json", &proj)
		_ = state.SaveJSON(filepath.Join(in.WorkspaceRoot, ".atlas"), "project.json", &proj)
	}

	isPreview := strings.EqualFold(in.Environment, "preview")
	args := []string{"deploy"}
	if isPreview {
		args = append(args, "--context", "deploy-preview")
	} else {
		args = append(args, "--prod")
	}
	args = append(args, "--site", siteID, "--json")
	if in.Token != "" {
		args = append(args, "--auth", in.Token)
	}
	if outDir != "" {
		// For Next.js projects where publish dir defaults to "out", only pass --dir if "out" actually exists
		// (e.g. static export). Otherwise let Netlify CLI handle standard Next.js (.next + serverless plugins).
		shouldAdd := true
		if outDir == "out" {
			_, err := os.Stat(filepath.Join(in.WorkspaceRoot, outDir))
			shouldAdd = err == nil
		}
		if shouldAdd {
			args = append(args, "--dir", outDir)
		}
	}
	lookupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	outStr, err := n.runner().Run(lookupCtx, in.WorkspaceRoot, "netlify", args...)
	if err != nil {
		return nil, fmt.Errorf("netlify deploy failed: %w (output: %s)", err, outStr)
	}

	var out struct {
		URL       string `json:"url"`
		DeployURL string `json:"deploy_url"`
		DeployID  string `json:"deploy_id"`
	}

	jsonStr, extractErr := extractJSONObject(outStr)
	if extractErr != nil {
		return nil, fmt.Errorf("failed to extract JSON from deploy output: %w\nOutput was: %s", extractErr, outStr)
	}

	if err := json.Unmarshal([]byte(jsonStr), &out); err != nil {
		return nil, fmt.Errorf("failed to parse netlify deploy json: %w\nOutput was: %s", err, outStr)
	}

	deployURL := out.URL
	if isPreview && out.DeployURL != "" {
		deployURL = out.DeployURL
	} else if deployURL == "" && out.DeployURL != "" {
		deployURL = out.DeployURL
	}

	return &deploy.Deployment{
		URL:         deployURL,
		Provider:    "netlify",
		ProviderRef: out.DeployID,
		SiteID:      siteID,
		DeployedAt:  time.Now().UTC(),
	}, nil
}

func (n *NetlifyProvider) HealthCheck(ctx context.Context, d *deploy.Deployment) error {
	return deploy.HTTPHealthCheck(ctx, d.URL, 200)
}

func resolveSiteID(in deploy.DeployInput) (string, error) {
	var proj struct {
		NetlifySiteID *string `json:"netlify_site_id"`
	}
	_ = state.LoadJSON(in.SessionDir, "project.json", &proj)

	siteID := ""
	if proj.NetlifySiteID != nil {
		siteID = *proj.NetlifySiteID
	}
	if siteID == "" && in.WorkspaceRoot != "" {
		var wsProj struct {
			NetlifySiteID *string `json:"netlify_site_id"`
		}
		if err := state.LoadJSON(filepath.Join(in.WorkspaceRoot, ".atlas"), "project.json", &wsProj); err == nil && wsProj.NetlifySiteID != nil {
			siteID = *wsProj.NetlifySiteID
		}
	}
	if siteID == "" {
		return "", fmt.Errorf("no netlify_site_id found in project.json")
	}
	return siteID, nil
}

func extractNetlifyDeployURL(raw, fallback string) string {
	if jsonStr, err := extractJSONObject(raw); err == nil {
		var restored struct {
			SSLURL string `json:"ssl_url"`
			URL    string `json:"url"`
		}
		if err := json.Unmarshal([]byte(jsonStr), &restored); err == nil {
			if restored.SSLURL != "" {
				return restored.SSLURL
			}
			if restored.URL != "" {
				return restored.URL
			}
		}
	}
	return fallback
}

func (n *NetlifyProvider) restoreSiteDeploy(ctx context.Context, d *deploy.Deployment, in deploy.DeployInput, opName string) (string, error) {
	if d == nil || d.ProviderRef == "" {
		return "", fmt.Errorf("netlify %s: no deploy_id (ProviderRef) found in deployment", opName)
	}

	siteID, err := resolveSiteID(in)
	if err != nil {
		return "", fmt.Errorf("netlify %s: %w", opName, err)
	}
	if d.SiteID != "" && d.SiteID != siteID {
		return "", fmt.Errorf("netlify %s: deployment site %q does not match resolved site %q", opName, d.SiteID, siteID)
	}

	token := in.Token
	if token == "" {
		payload := fmt.Sprintf(`{"site_id":%q,"deploy_id":%q}`, siteID, d.ProviderRef)
		outStr, err := n.runner().Run(ctx, in.WorkspaceRoot, "netlify", "api", "restoreSiteDeploy", "--data", payload)
		if err != nil {
			return "", fmt.Errorf("netlify %s: cli restoreSiteDeploy failed: %w (output: %s)", opName, err, outStr)
		}
		return extractNetlifyDeployURL(outStr, d.URL), nil
	}

	url := fmt.Sprintf("https://api.netlify.com/api/v1/sites/%s/deploys/%s/restore", siteID, d.ProviderRef)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		return "", fmt.Errorf("netlify %s: failed to create request: %w", opName, err)
	}

	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", fmt.Errorf("netlify %s: request failed: %w", opName, err)
	}
	defer resp.Body.Close()

	body, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("netlify %s: api returned status %d: %s", opName, resp.StatusCode, string(body))
	}

	return extractNetlifyDeployURL(string(body), d.URL), nil
}

func (n *NetlifyProvider) Rollback(ctx context.Context, to *deploy.Deployment, in deploy.DeployInput) error {
	_, err := n.restoreSiteDeploy(ctx, to, in, "rollback")
	return err
}

func (n *NetlifyProvider) Promote(ctx context.Context, d *deploy.Deployment, in deploy.DeployInput) (*deploy.Deployment, error) {
	prodURL, err := n.restoreSiteDeploy(ctx, d, in, "promote")
	if err != nil {
		return nil, err
	}
	return &deploy.Deployment{
		URL:         prodURL,
		Provider:    "netlify",
		ProviderRef: d.ProviderRef,
		SiteID:      d.SiteID,
		Environment: "production",
		DeployedAt:  time.Now().UTC(),
	}, nil
}

func netlifyEnvContext(env string) string {
	if strings.EqualFold(strings.TrimSpace(env), "preview") {
		return "deploy-preview"
	}
	return "production"
}

func (n *NetlifyProvider) ListEnvKeys(ctx context.Context, in deploy.DeployInput) ([]string, error) {
	siteID, err := resolveSiteID(in)
	if err != nil {
		return nil, fmt.Errorf("netlify env:list: %w", err)
	}

	args := []string{"env:list", "--context", netlifyEnvContext(in.Environment), "--site", siteID, "--json"}
	if in.Token != "" {
		args = append(args, "--auth", in.Token)
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	outStr, err := n.runner().Run(lookupCtx, in.WorkspaceRoot, "netlify", args...)
	if err != nil {
		// Never include raw CLI output in error messages because it may contain secret values.
		return nil, fmt.Errorf("netlify env:list failed: %w", err)
	}

	jsonStr, extractErr := extractJSONObject(outStr)
	if extractErr != nil {
		return nil, fmt.Errorf("netlify env:list: failed to extract JSON keys: %w", extractErr)
	}

	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal([]byte(jsonStr), &rawMap); err != nil {
		return nil, fmt.Errorf("netlify env:list: failed to parse JSON keys: %w", err)
	}

	keys := make([]string, 0, len(rawMap))
	for k := range rawMap {
		if k != "" {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys, nil
}

type netlifyDeployItem struct {
	ID           string `json:"id"`
	Context      string `json:"context"`
	DeploySSLURL string `json:"deploy_ssl_url"`
	DeployURL    string `json:"deploy_url"`
	URL          string `json:"url"`
}

func parseNetlifyDeployItems(rawJSON string) ([]netlifyDeployItem, error) {
	start := strings.Index(rawJSON, "[")
	end := strings.LastIndex(rawJSON, "]")
	if start == -1 || end == -1 || start > end {
		return nil, fmt.Errorf("no JSON array found in deploys output")
	}

	var items []netlifyDeployItem
	if err := json.Unmarshal([]byte(rawJSON[start:end+1]), &items); err != nil {
		return nil, fmt.Errorf("failed to parse netlify deploys json: %w", err)
	}
	return items, nil
}

func filterNetlifyPreviews(items []netlifyDeployItem, siteID string) []*deploy.Deployment {
	var previews []*deploy.Deployment
	for _, item := range items {
		if item.Context != "deploy-preview" {
			continue
		}
		u := item.DeploySSLURL
		if u == "" {
			u = item.DeployURL
		}
		if u == "" {
			u = item.URL
		}
		previews = append(previews, &deploy.Deployment{
			Provider:    "netlify",
			Environment: "preview",
			ProviderRef: item.ID,
			SiteID:      siteID,
			URL:         u,
		})
	}
	return previews
}

func (n *NetlifyProvider) ListPreviews(ctx context.Context, in deploy.DeployInput) ([]*deploy.Deployment, error) {
	siteID, err := resolveSiteID(in)
	if err != nil {
		return nil, fmt.Errorf("netlify list previews: %w", err)
	}

	const (
		perPage  = 100
		maxPages = 10
	)
	var allItems []netlifyDeployItem
	if in.Token == "" {
		for page := 1; page <= maxPages; page++ {
			payload := fmt.Sprintf(`{"site_id":%q,"page":%d,"per_page":%d}`, siteID, page, perPage)
			outStr, runErr := n.runner().Run(ctx, in.WorkspaceRoot, "netlify", "api", "listSiteDeploys", "--data", payload)
			if runErr != nil {
				return nil, fmt.Errorf("netlify list previews: cli listSiteDeploys failed: %w (output: %s)", runErr, outStr)
			}
			pageItems, parseErr := parseNetlifyDeployItems(outStr)
			if parseErr != nil {
				return nil, parseErr
			}
			allItems = append(allItems, pageItems...)
			if len(pageItems) < perPage {
				break
			}
		}
		return filterNetlifyPreviews(allItems, siteID), nil
	}

	for page := 1; page <= maxPages; page++ {
		url := fmt.Sprintf("https://api.netlify.com/api/v1/sites/%s/deploys?per_page=%d&page=%d", siteID, perPage, page)
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if reqErr != nil {
			return nil, fmt.Errorf("netlify list previews: failed to create request: %w", reqErr)
		}
		req.Header.Set("Authorization", "Bearer "+in.Token)

		resp, doErr := http.DefaultClient.Do(req)
		if doErr != nil {
			return nil, fmt.Errorf("netlify list previews: request failed: %w", doErr)
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()

		if resp.StatusCode >= 400 {
			return nil, fmt.Errorf("netlify list previews: api returned status %d: %s", resp.StatusCode, string(body))
		}

		pageItems, parseErr := parseNetlifyDeployItems(string(body))
		if parseErr != nil {
			return nil, parseErr
		}
		allItems = append(allItems, pageItems...)
		if len(pageItems) < perPage {
			break
		}
	}

	return filterNetlifyPreviews(allItems, siteID), nil
}

func (n *NetlifyProvider) DeletePreview(ctx context.Context, d *deploy.Deployment, in deploy.DeployInput) error {
	if d == nil || d.ProviderRef == "" {
		return fmt.Errorf("netlify preview delete: no deploy_id (ProviderRef) found in preview deployment")
	}

	siteID, err := resolveSiteID(in)
	if err != nil {
		return fmt.Errorf("netlify preview delete: %w", err)
	}
	if d.SiteID != "" && d.SiteID != siteID {
		return fmt.Errorf("netlify preview delete: deployment site %q does not match resolved site %q", d.SiteID, siteID)
	}

	if in.Token == "" {
		payload := fmt.Sprintf(`{"site_id":%q,"deploy_id":%q}`, siteID, d.ProviderRef)
		outStr, err := n.runner().Run(ctx, in.WorkspaceRoot, "netlify", "api", "deleteSiteDeploy", "--data", payload)
		if err != nil {
			return fmt.Errorf("netlify preview delete: cli deleteSiteDeploy failed: %w (output: %s)", err, outStr)
		}
		return nil
	}

	url := fmt.Sprintf("https://api.netlify.com/api/v1/sites/%s/deploys/%s", siteID, d.ProviderRef)
	req, err := http.NewRequestWithContext(ctx, http.MethodDelete, url, nil)
	if err != nil {
		return fmt.Errorf("netlify preview delete: failed to create request: %w", err)
	}

	req.Header.Set("Authorization", "Bearer "+in.Token)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("netlify preview delete: request failed: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("netlify preview delete: api returned status %d: %s", resp.StatusCode, string(body))
	}

	return nil
}

func resolveNetlifySite(ctx context.Context, runner deploy.CommandRunner, workspaceRoot string, inToken string) (string, error) {
	baseName := filepath.Base(workspaceRoot)
	// try creating
	id, err := createSite(ctx, runner, workspaceRoot, baseName, inToken)
	if err == nil {
		return id, nil
	}

	// Check if collision
	if strings.Contains(err.Error(), "already taken") || strings.Contains(strings.ToLower(err.Error()), "taken") || err != nil {
		suffix := make([]byte, 2)
		rand.Read(suffix)
		newName := fmt.Sprintf("%s-%s", baseName, hex.EncodeToString(suffix))

		return createSite(ctx, runner, workspaceRoot, newName, inToken)
	}

	return "", err
}

func createSite(ctx context.Context, runner deploy.CommandRunner, workspaceRoot string, name string, token string) (string, error) {
	// First, fetch accounts to get the team slug. This fixes the "No teams available" error.
	accountArgs := []string{"api", "listAccountsForUser"}
	if token != "" {
		accountArgs = append(accountArgs, "--auth", token)
	}

	accountsOut, err := runner.Run(ctx, workspaceRoot, "netlify", accountArgs...)
	if err != nil {
		if strings.Contains(accountsOut, "Unauthorized") || strings.Contains(accountsOut, "401") {
			return "", fmt.Errorf("netlify authentication failed: Unauthorized. Please check if your provided auth token is valid.")
		}
	} else {
		start := strings.Index(accountsOut, "[\n")
		if start == -1 {
			start = strings.Index(accountsOut, "[ \n")
		}
		if start == -1 {
			start = strings.Index(accountsOut, "[")
		}
		end := strings.LastIndex(accountsOut, "\n]")
		if start != -1 && end != -1 && start < end {
			jsonStr := accountsOut[start : end+2]
			var accounts []struct {
				Slug string `json:"slug"`
			}
			if unmarshalErr := json.Unmarshal([]byte(jsonStr), &accounts); unmarshalErr == nil && len(accounts) > 0 {
				// Found an account slug, let's use it
				args := []string{"sites:create", "--name", name, "-a", accounts[0].Slug, "--json"}
				if token != "" {
					args = append(args, "--auth", token)
				}
				outStr, err := runner.Run(ctx, workspaceRoot, "netlify", args...)
				if err != nil {
					return "", fmt.Errorf("creation failed: %w (output: %s)", err, outStr)
				}
				return parseSiteCreationJSON(outStr)
			}
		}
	}

	args := []string{"sites:create", "--name", name, "--json"}
	if token != "" {
		args = append(args, "--auth", token)
	}
	outStr, err := runner.Run(ctx, workspaceRoot, "netlify", args...)
	if err != nil {
		return "", fmt.Errorf("creation failed: %w (output: %s)", err, outStr)
	}
	return parseSiteCreationJSON(outStr)
}

func parseSiteCreationJSON(outStr string) (string, error) {

	jsonStr, extractErr := extractJSONObject(outStr)
	if extractErr != nil {
		return "", fmt.Errorf("failed to extract JSON from sites:create output: %w\nOutput was: %s", extractErr, outStr)
	}

	var out struct {
		ID string `json:"id"`
	}

	if err := json.Unmarshal([]byte(jsonStr), &out); err != nil {
		return "", fmt.Errorf("failed to parse sites:create json: %w\nOutput was: %s", err, outStr)
	}

	if out.ID == "" {
		return "", fmt.Errorf("creation successful but no site id returned. output: %s", outStr)
	}

	return out.ID, nil
}

func extractJSONObject(output string) (string, error) {
	start := strings.Index(output, "{")
	end := strings.LastIndex(output, "}")
	if start == -1 || end == -1 || start > end {
		return "", fmt.Errorf("no JSON object found in output")
	}
	return output[start : end+1], nil
}
