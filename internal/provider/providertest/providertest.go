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
	{"get returns the service", getFound},
	{"get of an absent name is ErrNotFound", notFound("missing")},
	{"get of an empty name is ErrNotFound", notFound("")},
	{"get of a malformed name is ErrNotFound", notFound("Bad_Name")},
	{"get of a path is ErrNotFound", notFound("a/b")},
	{"get of a too long name is ErrNotFound", notFound("a" + strings.Repeat("b", 49))},
	{"list honours a cancelled context", listCancelled},
	{"get honours a cancelled context", getCancelled},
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
	got, err := p.ListServices(context.Background())
	if err != nil {
		return fmt.Errorf("ListServices: %w", err)
	}
	want := seed()
	slices.SortFunc(want, func(a, b provider.Service) int { return strings.Compare(a.Name, b.Name) })
	if !slices.Equal(got, want) {
		return fmt.Errorf("ListServices = %v, want %v", got, want)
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

func listCancelled(p provider.Provider) error {
	if _, err := p.ListServices(cancelled()); !errors.Is(err, context.Canceled) {
		return fmt.Errorf("ListServices error = %s, want context.Canceled", fmt.Sprint(err))
	}
	return nil
}

func getCancelled(p provider.Provider) error {
	if _, err := p.GetService(cancelled(), "alpha"); !errors.Is(err, context.Canceled) {
		return fmt.Errorf("GetService error = %s, want context.Canceled", fmt.Sprint(err))
	}
	return nil
}

func cancelled() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	return ctx
}
