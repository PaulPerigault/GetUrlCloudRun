// Package provider defines the contract between the HTTP layer and the source
// of Cloud Run service data. Implementations live in provider/gcp (real API)
// and provider/fake (deterministic fixtures). This package is a leaf.
package provider

import (
	"context"
	"errors"
	"regexp"
)

// ErrNotFound is returned by GetService when no service has the given name.
var ErrNotFound = errors.New("service not found")

// ErrInvalidToken is returned by ListServices when a page token cannot be used.
var ErrInvalidToken = errors.New("invalid page token")

// MaxPageSize is the largest page a caller of the HTTP API may ask for.
const MaxPageSize = 200

// Page selects one page of a service list. The zero Page asks for every
// service. A Token without a Size asks for MaxPageSize services.
type Page struct {
	// Size is the maximum number of services to return.
	Size int
	// Token is the opaque cursor returned as the next page token by a
	// previous call. The empty string is the first page.
	Token string
}

// WithDefaultSize returns the page with a size when it only has a token.
func (p Page) WithDefaultSize() Page {
	if p.Size <= 0 && p.Token != "" {
		p.Size = MaxPageSize
	}
	return p
}

// serviceName is the Cloud Run service name grammar (1 to 49 characters).
var serviceName = regexp.MustCompile(`^[a-z]([-a-z0-9]{0,47}[a-z0-9])?$`)

// ValidName reports whether name is a well-formed Cloud Run service name.
func ValidName(name string) bool { return serviceName.MatchString(name) }

// Service is a Cloud Run service: its short name and its public URL.
type Service struct {
	Name string `json:"name"`
	URL  string `json:"url"`
}

// Provider reads Cloud Run services. Implementations must honour ctx
// cancellation and deadlines.
type Provider interface {
	// ListServices returns one page of services sorted by name, and the
	// token of the next page, empty when the list ends. The zero Page
	// returns every service and an empty token. An unusable Page.Token
	// returns ErrInvalidToken.
	ListServices(ctx context.Context, page Page) ([]Service, string, error)
	// GetService returns one service by its short name, or ErrNotFound.
	GetService(ctx context.Context, name string) (Service, error)
	// Name identifies the implementation ("fake" or "gcp") for logs and /health.
	Name() string
}
