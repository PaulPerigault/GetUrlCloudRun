// Package providertest states the provider.Provider contract once. Every
// implementation runs it from its own tests (ADR 0002).
package providertest

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
)

// Factory returns a provider whose source holds exactly the given services, in
// the given order. It releases what it opens with t.Cleanup.
type Factory func(t *testing.T, services []provider.Service) provider.Provider

type contractCase struct {
	name  string
	check func(provider.Provider) error
}

var cases = []contractCase{
	{"list is sorted by short name", listSorted},
	{"pages of one cover the list once", pagesCover(1)},
	{"pages of two cover the list once", pagesCover(2)},
	{"a page larger than the list is the last one", pagesCover(provider.MaxPageSize)},
	{"a token without a size continues the list", tokenAlone},
	{"list refuses an unusable token", listBadToken},
	{"get returns the service", getFound},
	{"get of an absent name is ErrNotFound", notFound("missing")},
	{"get of an empty name is ErrNotFound", notFound("")},
	{"get of a malformed name is ErrNotFound", notFound("Bad_Name")},
	{"get of a path is ErrNotFound", notFound("a/b")},
	{"get of a too long name is ErrNotFound", notFound("a" + strings.Repeat("b", 49))},
	{"list honours a cancelled context", listDone(cancelled, context.Canceled)},
	{"get honours a cancelled context", getDone(cancelled, context.Canceled)},
	{"list honours an expired deadline", listDone(expired, context.DeadlineExceeded)},
	{"get honours an expired deadline", getDone(expired, context.DeadlineExceeded)},
}

// Run runs every contract case as a subtest, each on a new provider.
func Run(t *testing.T, factory Factory) {
	t.Helper()
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if err := c.check(factory(t, seed())); err != nil {
				t.Error(err)
			}
		})
	}
}

// seed is deliberately unsorted: sorting is the job of the implementation.
func seed() []provider.Service {
	return []provider.Service{
		{Name: "zeta", URL: "https://zeta.example"},
		{Name: "alpha", URL: "https://alpha.example"},
		{Name: "mid-2", URL: "https://mid-2.example"},
	}
}

func listSorted(p provider.Provider) error {
	got, next, err := p.ListServices(context.Background(), provider.Page{})
	if err != nil {
		return fmt.Errorf("ListServices: %w", err)
	}
	if next != "" {
		return fmt.Errorf("ListServices of the whole list returned the token %q", next)
	}
	want := sorted(seed())
	if !slices.Equal(got, want) {
		return fmt.Errorf("ListServices = %v, want %v", got, want)
	}
	return nil
}

func sorted(services []provider.Service) []provider.Service {
	return slices.SortedFunc(slices.Values(services), func(a, b provider.Service) int {
		return strings.Compare(a.Name, b.Name)
	})
}

// pagesCover follows the tokens: every service comes exactly once, in pages
// that are sorted and full, except the last one.
func pagesCover(size int) func(provider.Provider) error {
	return func(p provider.Provider) error {
		want := seed()
		pages := (len(want) + size - 1) / size
		var got []provider.Service
		token := ""
		for i := 1; i <= pages; i++ {
			page, next, err := p.ListServices(context.Background(), provider.Page{Size: size, Token: token})
			if err != nil {
				return fmt.Errorf("page %d: %w", i, err)
			}
			full := min(size, len(want)-len(got))
			if len(page) != full || !slices.Equal(page, sorted(page)) || (next == "") != (i == pages) {
				return fmt.Errorf("page %d = %v, token %q, want %d sorted services", i, page, next, full)
			}
			got, token = append(got, page...), next
		}
		if !slices.Equal(sorted(got), sorted(want)) {
			return fmt.Errorf("pages = %v, want %v", got, want)
		}
		return nil
	}
}

func tokenAlone(p provider.Provider) error {
	first, next, err := p.ListServices(context.Background(), provider.Page{Size: 1})
	if err != nil {
		return fmt.Errorf("first page: %w", err)
	}
	rest, end, err := p.ListServices(context.Background(), provider.Page{Token: next})
	if err != nil {
		return fmt.Errorf("next page: %w", err)
	}
	got := append(first, rest...)
	if len(first) != 1 || end != "" || !slices.Equal(sorted(got), sorted(seed())) {
		return fmt.Errorf("services = %v, token %q, want every service once", got, end)
	}
	return nil
}

func listBadToken(p provider.Provider) error {
	page := provider.Page{Size: 1, Token: "not a token"}
	if _, _, err := p.ListServices(context.Background(), page); !errors.Is(err, provider.ErrInvalidToken) {
		return fmt.Errorf("ListServices error = %s, want ErrInvalidToken", fmt.Sprint(err))
	}
	return nil
}

func getFound(p provider.Provider) error {
	for _, want := range seed() {
		got, err := p.GetService(context.Background(), want.Name)
		if err != nil {
			return fmt.Errorf("GetService(%q): %w", want.Name, err)
		}
		if got != want {
			return fmt.Errorf("GetService(%q) = %v, want %v", want.Name, got, want)
		}
	}
	return nil
}

func notFound(name string) func(provider.Provider) error {
	return func(p provider.Provider) error {
		got, err := p.GetService(context.Background(), name)
		if !errors.Is(err, provider.ErrNotFound) || got != (provider.Service{}) {
			return fmt.Errorf("GetService(%q) = %v, %s, want ErrNotFound", name, got, fmt.Sprint(err))
		}
		return nil
	}
}

// doneContext returns a context that is over before the call.
type doneContext func() (context.Context, context.CancelFunc)

func listDone(done doneContext, want error) func(provider.Provider) error {
	return func(p provider.Provider) error {
		ctx, cancel := done()
		defer cancel()
		if _, _, err := p.ListServices(ctx, provider.Page{}); !errors.Is(err, want) {
			return fmt.Errorf("ListServices error = %s, want %w", fmt.Sprint(err), want)
		}
		return nil
	}
}

func getDone(done doneContext, want error) func(provider.Provider) error {
	return func(p provider.Provider) error {
		ctx, cancel := done()
		defer cancel()
		if _, err := p.GetService(ctx, "alpha"); !errors.Is(err, want) {
			return fmt.Errorf("GetService error = %s, want %w", fmt.Sprint(err), want)
		}
		return nil
	}
}

func cancelled() (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx, cancel
}

func expired() (context.Context, context.CancelFunc) {
	return context.WithDeadline(context.Background(), time.Unix(0, 0))
}
