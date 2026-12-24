// Command clientexample calls the private GetUrlCloudRun service with an
// identity token read from the Google Cloud metadata server. Run it on a
// Google Cloud machine whose service account has roles/run.invoker:
//
//	go run ./dev/clientexample -url https://SERVICE_URL
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	metadataBase = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/identity"
	apiPath      = "/api/v1/services"
	maxBody      = 1 << 20
	timeout      = 30 * time.Second
)

// config carries the two URLs so that tests can replace the metadata base.
type config struct {
	MetaURL    string
	ServiceURL string
}

func main() {
	u := flag.String("url", "", "service URL, for example https://SERVICE_URL")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cfg := config{MetaURL: metadataBase, ServiceURL: strings.TrimRight(*u, "/")}
	if err := run(ctx, http.DefaultClient, cfg, os.Stdout); err != nil {
		fmt.Fprintln(os.Stderr, "clientexample:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, client *http.Client, cfg config, out io.Writer) error {
	if cfg.ServiceURL == "" {
		return errors.New("missing -url")
	}
	token, err := identityToken(ctx, client, cfg.MetaURL, cfg.ServiceURL)
	if err != nil {
		return err
	}
	body, err := callService(ctx, client, cfg.ServiceURL, token)
	if err != nil {
		return err
	}
	_, err = out.Write(body)
	return err
}

// identityToken reads a token for audience from the metadata server. Errors
// name the step and never carry the token.
func identityToken(ctx context.Context, client *http.Client, metaURL, audience string) (string, error) {
	u, err := url.Parse(metaURL)
	if err != nil {
		return "", fmt.Errorf("metadata: parse url: %w", err)
	}
	q := u.Query()
	q.Set("audience", audience)
	u.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return "", fmt.Errorf("metadata: build request: %w", err)
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := client.Do(req)
	if err != nil {
		return "", fmt.Errorf("metadata: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return "", fmt.Errorf("metadata: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata: %s, want 200", resp.Status)
	}
	return strings.TrimSpace(string(body)), nil
}

// callService gets apiPath on the service with the bearer token. The error of
// a non-200 answer names the step and carries neither the token nor the body.
func callService(ctx context.Context, client *http.Client, serviceURL, token string) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, serviceURL+apiPath, nil)
	if err != nil {
		return nil, fmt.Errorf("service: build request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("service: request failed: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxBody))
	if err != nil {
		return nil, fmt.Errorf("service: read body: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("service: %s, want 200", resp.Status)
	}
	return body, nil
}
