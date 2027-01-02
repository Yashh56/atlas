package render

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/Yashh56/atlas/internal/build"
	"github.com/Yashh56/atlas/internal/cliutil"
	"github.com/Yashh56/atlas/internal/credentials"
	"github.com/Yashh56/atlas/internal/deploy"
	"github.com/Yashh56/atlas/internal/state"
)

type RenderProvider struct {
	BaseURL      string        // exposed for testing
	TickInterval time.Duration // exposed for testing
}

func (r *RenderProvider) Name() string { return "render" }

func (r *RenderProvider) Deploy(ctx context.Context, in deploy.DeployInput) (*deploy.Deployment, error) {
	progressOut := in.ProgressWriter
	if progressOut == nil {
		progressOut = os.Stdout
	}
	if strings.EqualFold(in.Environment, "preview") {
		return nil, fmt.Errorf("render does not support ad-hoc preview deployments via API; use --prod or Render PR previews")
	}
	var proj struct {
		RenderServiceID  *string `json:"render_service_id,omitempty"`
		RenderDatabaseID *string `json:"render_database_id,omitempty"`
		DjangoModule     *string `json:"django_module,omitempty"`
		RequiresDatabase *bool   `json:"requires_database,omitempty"`
		Git              struct {
			CommitSHA *string `json:"commit_sha"`
			Branch    *string `json:"branch"`
			Remote    *string `json:"remote"`
		} `json:"git"`
		Framework      *string `json:"framework"`
		PackageManager *string `json:"package_manager"`
	}
	_ = state.LoadJSON(in.SessionDir, "project.json", &proj)

	token := in.Token
	if token == "" {
		token = os.Getenv("RENDER_TOKEN")
		if token == "" {
			store, storeErr := credentials.Open()
			if storeErr == nil && store != nil {
				token, _ = store.GetSecret("render")
			}
		}
	}
	if token == "" {
		return nil, fmt.Errorf("render deploy: unauthorized. No RENDER_TOKEN or stored credential found")
	}

	commitSHA := ""
	if proj.Git.CommitSHA != nil {
		commitSHA = *proj.Git.CommitSHA
	}
	branch := "main"
	if proj.Git.Branch != nil {
		branch = *proj.Git.Branch
	}
	remote := ""
	if proj.Git.Remote != nil {
		remote = *proj.Git.Remote
	}

	ownerID, err := r.getOwnerID(ctx, token)
	if err != nil {
		return nil, fmt.Errorf("render deploy: %w", err)
	}

	var serviceID string
	provisionNewService := false
	if proj.RenderServiceID == nil || *proj.RenderServiceID == "" {
		provisionNewService = true
	} else {
		err := r.checkServiceExists(ctx, token, *proj.RenderServiceID)
		if err != nil && strings.Contains(err.Error(), "status 404") {
			fmt.Fprintf(progressOut, "  %s Previous Render service not found, reprovisioning...\n", cliutil.IconWarning)
			provisionNewService = true
		} else {
			serviceID = *proj.RenderServiceID
		}
	}

	dbConnString := ""
	if proj.Framework != nil && *proj.Framework == "django" {
		// Only provision Postgres if the project actually uses a database.
		// Default to true when the field is absent (conservative: assume DB needed).
		requiresDB := true
		if proj.RequiresDatabase != nil {
			requiresDB = *proj.RequiresDatabase
		}

		if requiresDB {
			provisionNewDB := false
			if proj.RenderDatabaseID == nil || *proj.RenderDatabaseID == "" {
				provisionNewDB = true
			} else {
				connStr, err := r.getDatabaseConnectionInfo(ctx, token, *proj.RenderDatabaseID)
				if err != nil {
					if strings.Contains(err.Error(), "status 404") {
						fmt.Fprintf(progressOut, "  %s Previous Render database not found, reprovisioning...\n", cliutil.IconWarning)
						provisionNewDB = true
					} else {
						return nil, fmt.Errorf("render deploy: failed to get database connection info: %w", err)
					}
				} else {
					dbConnString = connStr
				}
			}

			if provisionNewDB {
				if !provisionNewService {
					return nil, fmt.Errorf("render deploy: existing service %s is missing its database connection. Please clear the service ID from project.json to reprovision, or add the database ID", serviceID)
				}
				fmt.Fprintf(progressOut, "  %s Provisioning Postgres database on Render...\n", cliutil.IconArrow)
				dbID, err := r.createDatabase(ctx, token, ownerID, in.WorkspaceRoot)
				if err != nil {
					return nil, fmt.Errorf("render deploy: failed to provision database: %w", err)
				}
				proj.RenderDatabaseID = &dbID
				if saveErr := state.SaveJSON(filepath.Join(in.WorkspaceRoot, ".atlas"), "project.json", &proj); saveErr != nil {
					fmt.Fprintf(progressOut, "Warning: failed to save Render Database ID to project.json: %v\n", saveErr)
				}

				connStr, err := r.getDatabaseConnectionInfo(ctx, token, *proj.RenderDatabaseID)
				if err != nil {
					return nil, fmt.Errorf("render deploy: failed to get database connection info: %w", err)
				}
				dbConnString = connStr
			}
		}
		// else: no DB-requiring apps detected — skip provisioning entirely
	}

	if provisionNewService {
		// Attempt to create the service
		newServiceID, err := r.createService(ctx, token, ownerID, remote, branch, proj.Framework, proj.PackageManager, proj.DjangoModule, in.WorkspaceRoot, dbConnString)
		if err != nil {
			return nil, fmt.Errorf("render deploy: failed to automatically create service: %w", err)
		}
		serviceID = newServiceID
		// Save it back to project.json
		proj.RenderServiceID = &serviceID
		if saveErr := state.SaveJSON(filepath.Join(in.WorkspaceRoot, ".atlas"), "project.json", &proj); saveErr != nil {
			fmt.Fprintf(progressOut, "Warning: failed to save newly created Render Service ID to project.json: %v\n", saveErr)
		}
	}

	// 1. Trigger the deploy
	payload := map[string]string{
		"clearCache": "do_not_clear",
	}
	if commitSHA != "" {
		payload["commitId"] = commitSHA
	}

	bodyData, _ := json.Marshal(payload)

	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}

	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/v1/services/%s/deploys", baseURL, serviceID), bytes.NewReader(bodyData))
	if err != nil {
		return nil, fmt.Errorf("render deploy: creating trigger request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("render deploy: triggering deploy: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("render deploy: trigger failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var triggerResult struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&triggerResult); err != nil {
		return nil, fmt.Errorf("render deploy: decoding trigger response: %w", err)
	}

	deployID := triggerResult.ID
	if deployID == "" {
		return nil, fmt.Errorf("render deploy: no deploy ID returned")
	}

	// 2. Poll for status
	timeout := time.After(5 * time.Minute)
	interval := r.TickInterval
	if interval == 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-timeout:
			return nil, fmt.Errorf("render deploy: timed out after 5 minutes waiting for deploy %s", deployID)
		case <-ticker.C:
			baseURL := r.BaseURL
			if baseURL == "" {
				baseURL = "https://api.render.com"
			}
			statusReq, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/v1/services/%s/deploys/%s", baseURL, serviceID, deployID), nil)
			if err != nil {
				return nil, fmt.Errorf("render deploy: creating status request: %w", err)
			}
			statusReq.Header.Set("Authorization", "Bearer "+token)
			statusReq.Header.Set("Accept", "application/json")

			statusResp, err := http.DefaultClient.Do(statusReq)
			if err != nil {
				return nil, fmt.Errorf("render deploy: checking status: %w", err)
			}

			if statusResp.StatusCode >= 400 {
				statusResp.Body.Close()
				return nil, fmt.Errorf("render deploy: status check failed with %d", statusResp.StatusCode)
			}

			var statusResult struct {
				Status string `json:"status"`
			}
			err = json.NewDecoder(statusResp.Body).Decode(&statusResult)
			statusResp.Body.Close()
			if err != nil {
				return nil, fmt.Errorf("render deploy: decoding status: %w", err)
			}

			switch statusResult.Status {
			case "live":
				fmt.Fprintln(progressOut) // Complete the line of dots
				return r.fetchServiceURL(ctx, serviceID, token, commitSHA)
			case "build_failed", "update_failed", "canceled", "deactivated":
				fmt.Fprintln(progressOut) // Complete the line of dots
				return nil, fmt.Errorf("render deploy: deploy failed with status %q", statusResult.Status)
			default:
				// Print visual feedback while polling
				fmt.Fprint(progressOut, ".")
			}
		}
	}
}

func (r *RenderProvider) fetchServiceURL(ctx context.Context, serviceID, token, commitSHA string) (*deploy.Deployment, error) {
	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/v1/services/%s", baseURL, serviceID), nil)
	if err != nil {
		return nil, fmt.Errorf("render deploy: creating fetch service request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("render deploy: fetching service details: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return nil, fmt.Errorf("render deploy: fetching service details failed with status %d", resp.StatusCode)
	}

	var serviceResp struct {
		ServiceDetails map[string]interface{} `json:"serviceDetails"`
		Service        *struct {
			ServiceDetails map[string]interface{} `json:"serviceDetails"`
		} `json:"service"`
	}

	bodyBytes, _ := io.ReadAll(resp.Body)
	if err := json.Unmarshal(bodyBytes, &serviceResp); err != nil {
		return nil, fmt.Errorf("render deploy: decoding service details: %w", err)
	}

	url := ""

	// Check if wrapped in "service"
	details := serviceResp.ServiceDetails
	if serviceResp.Service != nil && serviceResp.Service.ServiceDetails != nil {
		details = serviceResp.Service.ServiceDetails
	}

	if u, exists := details["url"].(string); exists && u != "" {
		url = u
	} else {
		// Fallback for older API versions where url might be nested
		for _, v := range details {
			if detailMap, ok := v.(map[string]interface{}); ok {
				if nestedU, exists := detailMap["url"].(string); exists {
					url = nestedU
					break
				}
			}
		}
	}

	if url == "" {
		return nil, fmt.Errorf("render deploy: could not find URL in service details. Response was: %s", string(bodyBytes))
	}

	return &deploy.Deployment{
		URL:         url,
		Provider:    "render",
		ProviderRef: commitSHA, // Guaranteed to be set by pre-deploy checks
		ServiceID:   serviceID,
		DeployedAt:  time.Now().UTC(),
	}, nil
}

func (r *RenderProvider) HealthCheck(ctx context.Context, d *deploy.Deployment) error {
	return deploy.HTTPHealthCheck(ctx, d.URL, 200)
}

func (r *RenderProvider) ListEnvKeys(ctx context.Context, in deploy.DeployInput) ([]string, error) {
	var proj struct {
		RenderServiceID *string `json:"render_service_id"`
	}
	if in.SessionDir != "" {
		_ = state.LoadJSON(in.SessionDir, "project.json", &proj)
	}

	serviceID := ""
	if proj.RenderServiceID != nil {
		serviceID = *proj.RenderServiceID
	}
	if serviceID == "" && in.WorkspaceRoot != "" {
		var wsProj struct {
			RenderServiceID *string `json:"render_service_id"`
		}
		if err := state.LoadJSON(filepath.Join(in.WorkspaceRoot, ".atlas"), "project.json", &wsProj); err == nil && wsProj.RenderServiceID != nil {
			serviceID = *wsProj.RenderServiceID
		}
	}
	if serviceID == "" {
		return nil, fmt.Errorf("render env list: no render_service_id found in project.json")
	}

	token := in.Token
	if token == "" {
		token = os.Getenv("RENDER_TOKEN")
		if token == "" {
			store, storeErr := credentials.Open()
			if storeErr == nil && store != nil {
				token, _ = store.GetSecret("render")
			}
		}
	}
	if token == "" {
		return nil, fmt.Errorf("render env list: unauthorized. No RENDER_TOKEN or stored credential found")
	}

	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}

	const (
		pageLimit        = 100
		maxPages         = 20
		maxResponseBytes = 2 << 20
	)
	seen := make(map[string]struct{})
	cursor := ""
	for page := 0; page < maxPages; page++ {
		endpoint := fmt.Sprintf("%s/v1/services/%s/env-vars?limit=%d", baseURL, serviceID, pageLimit)
		if cursor != "" {
			endpoint += "&cursor=" + url.QueryEscape(cursor)
		}

		reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("render env list: creating request: %w", err)
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Accept", "application/json")

		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			cancel()
			return nil, fmt.Errorf("render env list: request failed: %w", err)
		}
		body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxResponseBytes))
		resp.Body.Close()
		cancel()

		if resp.StatusCode >= 400 {
			// Never include response body in error messages because it may contain secret values.
			return nil, fmt.Errorf("render env list: api returned status %d", resp.StatusCode)
		}
		if readErr != nil {
			return nil, fmt.Errorf("render env list: failed to read response: %w", readErr)
		}

		var items []struct {
			Cursor string `json:"cursor"`
			EnvVar struct {
				Key string `json:"key"`
			} `json:"envVar"`
		}
		if err := json.Unmarshal(body, &items); err != nil {
			return nil, fmt.Errorf("render env list: failed to decode response: %w", err)
		}
		if len(items) == 0 {
			break
		}
		for _, item := range items {
			if item.EnvVar.Key != "" {
				seen[item.EnvVar.Key] = struct{}{}
			}
		}
		nextCursor := items[len(items)-1].Cursor
		if nextCursor == "" || nextCursor == cursor {
			break
		}
		cursor = nextCursor
	}
	keys := make([]string, 0, len(seen))
	for k := range seen {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys, nil
}

func (r *RenderProvider) Rollback(ctx context.Context, to *deploy.Deployment, in deploy.DeployInput) error {
	var proj struct {
		RenderServiceID *string `json:"render_service_id"`
	}
	_ = state.LoadJSON(in.SessionDir, "project.json", &proj)

	serviceID := ""
	if proj.RenderServiceID != nil {
		serviceID = *proj.RenderServiceID
	}
	if serviceID == "" && in.WorkspaceRoot != "" {
		var wsProj struct {
			RenderServiceID *string `json:"render_service_id"`
		}
		if err := state.LoadJSON(filepath.Join(in.WorkspaceRoot, ".atlas"), "project.json", &wsProj); err == nil && wsProj.RenderServiceID != nil {
			serviceID = *wsProj.RenderServiceID
		}
	}
	if serviceID == "" {
		return fmt.Errorf("render rollback: no render_service_id found in project.json")
	}

	token := in.Token
	if token == "" {
		return fmt.Errorf("render rollback: unauthorized. No token provided")
	}

	if to.ServiceID != "" {
		if to.ServiceID != serviceID {
			return fmt.Errorf("render rollback: deployment service %q does not match resolved service %q", to.ServiceID, serviceID)
		}
	} else {
		if to.URL == "" {
			return fmt.Errorf("render rollback: legacy deployment record is missing both ServiceID and URL")
		}
		fetched, fetchErr := r.fetchServiceURL(ctx, serviceID, token, to.ProviderRef)
		if fetchErr != nil || fetched == nil || strings.TrimRight(fetched.URL, "/") != strings.TrimRight(to.URL, "/") {
			return fmt.Errorf("render rollback: legacy deployment URL %q could not be verified against service %q", to.URL, serviceID)
		}
	}

	if to.ProviderRef == "" {
		return fmt.Errorf("render rollback: missing ProviderRef (commit_sha) on deployment")
	}

	payload := map[string]string{
		"commitId":   to.ProviderRef,
		"clearCache": "do_not_clear",
	}

	bodyData, _ := json.Marshal(payload)

	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}

	req, err := http.NewRequestWithContext(ctx, "POST", fmt.Sprintf("%s/v1/services/%s/deploys", baseURL, serviceID), bytes.NewReader(bodyData))
	if err != nil {
		return fmt.Errorf("render rollback: creating trigger request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("render rollback: triggering deploy: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(resp.Body)
		return fmt.Errorf("render rollback: trigger failed with status %d: %s", resp.StatusCode, string(bodyBytes))
	}

	var triggerResult struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&triggerResult); err != nil {
		return fmt.Errorf("render rollback: decoding trigger response: %w", err)
	}

	deployID := triggerResult.ID
	if deployID == "" {
		return fmt.Errorf("render rollback: no deploy ID returned")
	}

	progressOut := in.ProgressWriter
	if progressOut == nil {
		progressOut = os.Stdout
	}

	// Poll for status
	timeout := time.After(5 * time.Minute)
	interval := r.TickInterval
	if interval == 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timeout:
			return fmt.Errorf("render rollback: timed out after 5 minutes waiting for deploy %s", deployID)
		case <-ticker.C:
			statusReq, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/v1/services/%s/deploys/%s", baseURL, serviceID, deployID), nil)
			if err != nil {
				return fmt.Errorf("render rollback: creating status request: %w", err)
			}
			statusReq.Header.Set("Authorization", "Bearer "+token)
			statusReq.Header.Set("Accept", "application/json")

			statusResp, err := http.DefaultClient.Do(statusReq)
			if err != nil {
				return fmt.Errorf("render rollback: checking status: %w", err)
			}

			if statusResp.StatusCode >= 400 {
				statusResp.Body.Close()
				return fmt.Errorf("render rollback: status check failed with %d", statusResp.StatusCode)
			}

			var statusResult struct {
				Status string `json:"status"`
			}
			err = json.NewDecoder(statusResp.Body).Decode(&statusResult)
			statusResp.Body.Close()
			if err != nil {
				return fmt.Errorf("render rollback: decoding status: %w", err)
			}

			switch statusResult.Status {
			case "live":
				fmt.Fprintln(progressOut) // visual formatting
				return nil
			case "build_failed", "update_failed", "canceled", "deactivated":
				fmt.Fprintln(progressOut) // visual formatting
				return fmt.Errorf("render rollback: deploy failed with status %q", statusResult.Status)
			default:
				fmt.Fprint(progressOut, ".") // visual feedback
			}
		}
	}
}

func (r *RenderProvider) getOwnerID(ctx context.Context, token string) (string, error) {
	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}
	reqOwner, err := http.NewRequestWithContext(ctx, "GET", baseURL+"/v1/owners", nil)
	if err != nil {
		return "", err
	}
	reqOwner.Header.Set("Authorization", "Bearer "+token)
	reqOwner.Header.Set("Accept", "application/json")

	respOwner, err := http.DefaultClient.Do(reqOwner)
	if err != nil {
		return "", err
	}
	defer respOwner.Body.Close()

	if respOwner.StatusCode >= 400 {
		return "", fmt.Errorf("fetching owners failed with status %d", respOwner.StatusCode)
	}

	var owners []struct {
		Owner struct {
			ID string `json:"id"`
		} `json:"owner"`
	}
	if err := json.NewDecoder(respOwner.Body).Decode(&owners); err != nil {
		return "", err
	}
	if len(owners) == 0 {
		return "", fmt.Errorf("no Render owners found for this token")
	}
	return owners[0].Owner.ID, nil
}

func (r *RenderProvider) createService(ctx context.Context, token, ownerID, remote, branch string, fw, pm, djangoModule *string, workspaceRoot, dbConnString string) (string, error) {
	if remote == "" {
		return "", fmt.Errorf("no remote Git repository configured. Please push your code to GitHub/GitLab first")
	}

	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}

	// Determine service details based on heuristics
	serviceType := "web_service"
	buildCommand := "npm install && npm run build"
	startCommand := "npm start"
	publishPath := ""

	packageManager := "npm"
	if pm != nil && *pm != "" {
		packageManager = *pm
	}

	framework := ""
	if fw != nil {
		framework = *fw
	}

	// Determine service type and publish path
	switch framework {
	case "react", "vue":
		serviceType = "static_site"
		if p, err := build.ResolvePublishDir(framework, packageManager, workspaceRoot); err == nil {
			publishPath = p
		} else {
			publishPath = "dist"
		}
	case "nextjs", "express", "node", "go", "django":
		serviceType = "web_service"
	}

	// Resolve build command using the shared table
	cmd, args, _ := build.ResolveBuildCommand(framework, packageManager)
	if cmd != "" {
		// Render needs a single shell string
		buildStr := cmd
		for _, arg := range args {
			buildStr += " " + arg
		}

		if cmd == "go" {
			buildCommand = "go build -o app"
		} else {
			// Prepend the install command for JS/TS
			buildCommand = fmt.Sprintf("%s install && %s", packageManager, buildStr)
		}
	}

	if framework == "django" {
		buildCommand = "./build.sh"
	}

	// Resolve start command
	if framework == "go" {
		startCommand = "./app"
	} else if framework == "nextjs" {
		startCommand = fmt.Sprintf("%s run start", packageManager)
	} else if framework == "express" || framework == "node" {
		startCommand = "node index.js"
	} else if framework == "django" {
		modName := "myproject"
		if djangoModule != nil && *djangoModule != "" {
			modName = *djangoModule
		}

		hasGunicorn := false
		hasUvicorn := false
		if reqBytes, err := os.ReadFile(filepath.Join(workspaceRoot, "requirements.txt")); err == nil {
			reqContent := strings.ToLower(string(reqBytes))
			hasGunicorn = strings.Contains(reqContent, "gunicorn")
			hasUvicorn = strings.Contains(reqContent, "uvicorn")
		}

		if hasGunicorn && hasUvicorn {
			startCommand = fmt.Sprintf("python -m gunicorn %s.asgi:application -k uvicorn.workers.UvicornWorker", modName)
		} else if hasUvicorn {
			startCommand = fmt.Sprintf("python -m uvicorn %s.asgi:application --host 0.0.0.0", modName)
		} else {
			startCommand = fmt.Sprintf("python -m gunicorn %s.wsgi:application", modName)
		}
	} else {
		startCommand = fmt.Sprintf("%s start", packageManager)
	}

	repoName := filepath.Base(remote)
	repoName = repoName[:len(repoName)-len(filepath.Ext(repoName))] // strip .git if present
	if repoName == "" {
		repoName = "atlas-service"
	}

	// Calculate rootDir if the workspace is in a subdirectory of the git repo
	rootDir := ""
	gitCmd := exec.Command("git", "rev-parse", "--show-toplevel")
	gitCmd.Dir = workspaceRoot
	if out, err := gitCmd.Output(); err == nil {
		gitRoot := strings.TrimSpace(string(out))
		// git outputs paths with forward slashes even on Windows, so we use filepath.ToSlash
		if rel, err := filepath.Rel(filepath.ToSlash(gitRoot), filepath.ToSlash(workspaceRoot)); err == nil {
			if rel != "." && rel != "" {
				rootDir = filepath.ToSlash(rel)
			}
		}
	}

	filterPaths := []string{
		"src/**",
		"public/**",
		"package.json",
		"package-lock.json",
		"vite.config.js",
	}
	if framework == "django" || framework == "python" || framework == "flask" || framework == "fastapi" {
		filterPaths = []string{
			"**/*.py",
			"requirements.txt",
			"build.sh",
			"manage.py",
		}
	} else if framework == "go" {
		filterPaths = []string{
			"**/*.go",
			"go.mod",
			"go.sum",
		}
	}

	// Payload for POST /v1/services
	payload := map[string]interface{}{
		"type":    serviceType,
		"ownerId": ownerID,
		"name":    repoName,
		"repo":    remote, // e.g. https://github.com/user/repo
		"branch":  branch,
		"rootDir": rootDir,
		"buildFilter": map[string]interface{}{
			"paths": filterPaths,
			"ignoredPaths": []string{
				"README.md",
				".gitignore",
				"docs/**",
				".github/**",
			},
		},
	}

	serviceDetails := map[string]interface{}{}

	// Add type-specific details
	if serviceType == "static_site" {
		serviceDetails["buildCommand"] = buildCommand
		serviceDetails["publishPath"] = publishPath
	} else {
		// web_service configuration
		serviceDetails["pullRequestPreviewsEnabled"] = "no"
		serviceDetails["previews"] = map[string]string{"generation": "off"}
		serviceDetails["plan"] = "free"

		env := "node"
		if framework == "go" {
			env = "go"
		} else if framework == "django" {
			env = "python"
		}

		serviceDetails["runtime"] = env
		serviceDetails["env"] = env
		serviceDetails["envSpecificDetails"] = map[string]string{
			"buildCommand": buildCommand,
			"startCommand": startCommand,
		}

		if framework == "django" {
			// Generate a secret key
			keyBytes := make([]byte, 32)
			rand.Read(keyBytes)
			secretKey := hex.EncodeToString(keyBytes)

			// Try to store securely if possible
			store, _ := credentials.Open()
			if store != nil {
				repoNameBase := filepath.Base(workspaceRoot)
				_ = store.SetSecret(fmt.Sprintf("%s_django_secret", repoNameBase), secretKey)
			}

			envVars := []map[string]interface{}{
				{
					"key":   "WEB_CONCURRENCY",
					"value": "4",
				},
				{
					"key":   "SECRET_KEY",
					"value": secretKey,
				},
				{
					"key":   "PYTHON_VERSION",
					"value": "3.10.13",
				},
			}
			// Only wire DATABASE_URL when a Postgres resource was actually provisioned
			if dbConnString != "" {
				envVars = append([]map[string]interface{}{
					{
						"key":   "DATABASE_URL",
						"value": dbConnString,
					},
				}, envVars...)
			}
			serviceDetails["envVars"] = envVars
		}
	}

	payload["serviceDetails"] = serviceDetails

	bodyData, _ := json.Marshal(payload)
	reqCreate, err := http.NewRequestWithContext(ctx, "POST", baseURL+"/v1/services", bytes.NewReader(bodyData))
	if err != nil {
		return "", err
	}
	reqCreate.Header.Set("Authorization", "Bearer "+token)
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("Accept", "application/json")

	respCreate, err := http.DefaultClient.Do(reqCreate)
	if err != nil {
		return "", err
	}
	defer respCreate.Body.Close()

	if respCreate.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(respCreate.Body)
		return "", fmt.Errorf("failed to create service (status %d): %s\n\n⚠ WARNING: Ensure you have granted Render access to your GitHub repository in the Render Dashboard.", respCreate.StatusCode, string(bodyBytes))
	}

	var createResult struct {
		Service struct {
			ID string `json:"id"`
		} `json:"service"`
	}
	if err := json.NewDecoder(respCreate.Body).Decode(&createResult); err != nil {
		return "", err
	}
	if createResult.Service.ID == "" {
		return "", fmt.Errorf("no service ID returned from Render API")
	}

	return createResult.Service.ID, nil
}

func (r *RenderProvider) createDatabase(ctx context.Context, token, ownerID, workspaceRoot string) (string, error) {
	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}

	repoName := filepath.Base(workspaceRoot)
	if repoName == "" || repoName == "." {
		repoName = "atlas"
	}

	randBytes := make([]byte, 3)
	rand.Read(randBytes)
	dbName := repoName + "-db-" + hex.EncodeToString(randBytes)

	payload := map[string]interface{}{
		"name":    dbName,
		"ownerId": ownerID,
		"plan":    "free",
		"version": "16",
	}

	bodyData, _ := json.Marshal(payload)
	reqCreate, err := http.NewRequestWithContext(ctx, "POST", baseURL+"/v1/postgres", bytes.NewReader(bodyData))
	if err != nil {
		return "", err
	}
	reqCreate.Header.Set("Authorization", "Bearer "+token)
	reqCreate.Header.Set("Content-Type", "application/json")
	reqCreate.Header.Set("Accept", "application/json")

	respCreate, err := http.DefaultClient.Do(reqCreate)
	if err != nil {
		return "", err
	}
	defer respCreate.Body.Close()

	if respCreate.StatusCode >= 400 {
		bodyBytes, _ := io.ReadAll(respCreate.Body)
		return "", fmt.Errorf("failed to create database (status %d): %s", respCreate.StatusCode, string(bodyBytes))
	}

	var createResult struct {
		ID string `json:"id"`
	}
	if err := json.NewDecoder(respCreate.Body).Decode(&createResult); err != nil {
		return "", err
	}
	if createResult.ID == "" {
		return "", fmt.Errorf("no database ID returned from Render API")
	}

	return createResult.ID, nil
}

func (r *RenderProvider) getDatabaseConnectionInfo(ctx context.Context, token, dbID string) (string, error) {
	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/v1/postgres/%s/connection-info", baseURL, dbID), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()

	if resp.StatusCode >= 400 {
		return "", fmt.Errorf("failed to fetch database connection info (status %d)", resp.StatusCode)
	}

	var info struct {
		InternalConnectionString string `json:"internalConnectionString"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&info); err != nil {
		return "", err
	}
	return info.InternalConnectionString, nil
}

func (r *RenderProvider) checkServiceExists(ctx context.Context, token, serviceID string) error {
	baseURL := r.BaseURL
	if baseURL == "" {
		baseURL = "https://api.render.com"
	}
	req, err := http.NewRequestWithContext(ctx, "GET", fmt.Sprintf("%s/v1/services/%s", baseURL, serviceID), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "application/json")

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()

	if resp.StatusCode == 404 {
		return fmt.Errorf("status 404")
	}
	if resp.StatusCode >= 400 {
		return fmt.Errorf("status %d", resp.StatusCode)
	}
	return nil
}
