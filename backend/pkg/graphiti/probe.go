package graphiti

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// CheckHealth probes the Graphiti HTTP health endpoint. It is used by the
// startup dependency gate so PentAGI never starts with a disabled client.
func CheckHealth(ctx context.Context, url string, timeout time.Duration) error {
	if strings.TrimSpace(url) == "" {
		return fmt.Errorf("graphiti url is empty")
	}
	if timeout <= 0 {
		timeout = 5 * time.Second
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		strings.TrimRight(url, "/")+"/healthcheck", nil)
	if err != nil {
		return err
	}

	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("graphiti health check failed: %w", err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("graphiti health check returned status %d", resp.StatusCode)
	}
	return nil
}
