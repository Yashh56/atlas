package deploy

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"time"
)

// HealthCheckOptions configures custom HTTP health check behavior.
type HealthCheckOptions struct {
	Path             string
	ExpectedStatuses []int
	Timeout          time.Duration
}

// HTTPHealthCheck performs an HTTP GET request to the given URL and verifies
// that the status code matches expectedStatus. It retries on failure to handle
// cold starts or brief DNS propagation delays.
func HTTPHealthCheck(ctx context.Context, url string, expectedStatus int) error {
	return HTTPHealthCheckWithOptions(ctx, url, HealthCheckOptions{
		ExpectedStatuses: []int{expectedStatus},
	})
}

// HTTPHealthCheckWithOptions performs an HTTP GET request to baseURL (optionally
// joined with opts.Path) and verifies that the status code matches one of
// opts.ExpectedStatuses (defaulting to 200 OK). It retries on network errors,
// 5xx responses, and 404 responses (unless 404 is an expected status).
func HTTPHealthCheckWithOptions(ctx context.Context, baseURL string, opts HealthCheckOptions) error {
	if baseURL == "" {
		return fmt.Errorf("healthcheck: URL is empty")
	}

	// Add https prefix if missing.
	targetURL := baseURL
	if len(targetURL) < 4 || targetURL[:4] != "http" {
		targetURL = "https://" + targetURL
	}

	if opts.Path != "" {
		targetURL = strings.TrimRight(targetURL, "/") + "/" + strings.TrimLeft(opts.Path, "/")
	}

	expected := opts.ExpectedStatuses
	if len(expected) == 0 {
		expected = []int{http.StatusOK}
	}

	isExpected := func(code int) bool {
		for _, s := range expected {
			if code == s {
				return true
			}
		}
		return false
	}

	client := http.DefaultClient
	if opts.Timeout > 0 {
		client = &http.Client{Timeout: opts.Timeout}
	}

	maxRetries := 5
	baseBackoff := 2 * time.Second

	for i := 0; i < maxRetries; i++ {
		req, err := http.NewRequestWithContext(ctx, "GET", targetURL, nil)
		if err != nil {
			return fmt.Errorf("healthcheck: failed to create request: %w", err)
		}

		resp, err := client.Do(req)

		// If network error or context canceled, evaluate if we can retry
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			// Wait and retry
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(baseBackoff * time.Duration(i+1)):
			}
			continue
		}

		statusCode := resp.StatusCode
		resp.Body.Close()

		if isExpected(statusCode) {
			return nil // Healthy!
		}

		// 5xx errors or 404 Not Found often recover during cold starts/propagation, wait and retry.
		if (statusCode >= 500 && statusCode < 600) || statusCode == http.StatusNotFound {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(baseBackoff * time.Duration(i+1)):
			}
			continue
		}

		// Other 4xx or unexpected status -> immediately unhealthy
		return fmt.Errorf("healthcheck: expected status %v, got %d", expected, statusCode)
	}

	return fmt.Errorf("healthcheck: failed after %d retries, unable to get status %v from %s", maxRetries, expected, targetURL)
}
