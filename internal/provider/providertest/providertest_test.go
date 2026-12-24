package providertest

import (
	"context"
	"errors"
	"testing"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/fake"
)

// broken violates every clause: it does not sort, returns the wrong service
// and ignores the context.
type broken struct{ err error }

func (b broken) Name() string { return "broken" }

func (b broken) ListServices(context.Context) ([]provider.Service, error) {
	return seed(), b.err
}

func (b broken) GetService(context.Context, string) (provider.Service, error) {
	return provider.Service{Name: "other"}, b.err
}

func TestRun(t *testing.T) {
	Run(t, func(_ *testing.T, services []provider.Service) provider.Provider {
		return fake.NewFrom(services)
	})
}

func TestCasesRejectABrokenProvider(t *testing.T) {
	providers := map[string]broken{"wrong answers": {}, "failures": {err: errors.New("boom")}}
	for name, p := range providers {
		for _, c := range cases {
			t.Run(name+"/"+c.name, func(t *testing.T) {
				if c.check(p) == nil {
					t.Error("the case accepted a broken provider")
				}
			})
		}
	}
}
