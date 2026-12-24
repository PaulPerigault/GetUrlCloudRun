// Package fake is a deterministic in-memory provider backed by recorded
// fixtures. It lets the binary, the tests and the demo run without a GCP
// account or any network access.
package fake

import (
	"context"
	_ "embed" // fixtures are embedded in the binary
	"encoding/json"
	"fmt"
	"sort"
	"strconv"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
)

//go:embed services.json
var fixtures []byte

// Provider serves a fixed list of services.
type Provider struct {
	services []provider.Service
}

// New returns a provider loaded with the embedded fixtures.
func New() (*Provider, error) {
	var services []provider.Service
	if err := json.Unmarshal(fixtures, &services); err != nil {
		return nil, fmt.Errorf("fake: decode fixtures: %w", err)
	}
	return NewFrom(services), nil
}

// NewFrom returns a provider serving the given services, sorted by name.
func NewFrom(services []provider.Service) *Provider {
	sorted := append([]provider.Service(nil), services...)
	sort.Slice(sorted, func(i, j int) bool { return sorted[i].Name < sorted[j].Name })
	return &Provider{services: sorted}
}

// Name implements provider.Provider.
func (p *Provider) Name() string { return "fake" }

// ListServices implements provider.Provider with in-memory paging: the page
// token is the index of the first service of the next page.
func (p *Provider) ListServices(ctx context.Context, page provider.Page) ([]provider.Service, string, error) {
	if err := ctx.Err(); err != nil {
		return nil, "", fmt.Errorf("fake: list services: %w", err)
	}
	page = page.WithDefaultSize()
	start, err := fakeStart(page.Token, len(p.services))
	if err != nil {
		return nil, "", err
	}
	all := append([]provider.Service(nil), p.services...)
	if page.Size <= 0 {
		return all, "", nil
	}
	end := min(start+page.Size, len(all))
	next := ""
	if end < len(all) {
		next = strconv.Itoa(end)
	}
	return all[start:end], next, nil
}

// fakeStart turns a page token into an index clamped to [0, n].
func fakeStart(token string, n int) (int, error) {
	if token == "" {
		return 0, nil
	}
	i, err := strconv.Atoi(token)
	if err != nil || i < 0 {
		return 0, fmt.Errorf("%w: %q", provider.ErrInvalidToken, token)
	}
	return min(i, n), nil
}

// GetService implements provider.Provider.
func (p *Provider) GetService(ctx context.Context, name string) (provider.Service, error) {
	if err := ctx.Err(); err != nil {
		return provider.Service{}, fmt.Errorf("fake: get service: %w", err)
	}
	for _, s := range p.services {
		if s.Name == name {
			return s, nil
		}
	}
	return provider.Service{}, fmt.Errorf("%w: %s", provider.ErrNotFound, name)
}
