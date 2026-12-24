package providertest

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/fake"
)

// broken violates every clause: it does not sort, returns the wrong service
// and ignores the context.
type broken struct{ err error }

func (b broken) Name() string { return "broken" }

func (b broken) ListServices(context.Context, provider.Page) ([]provider.Service, string, error) {
	return seed(), "", b.err
}

func (b broken) GetService(context.Context, string) (provider.Service, error) {
	return provider.Service{Name: "other"}, b.err
}

func TestRun(t *testing.T) {
	Run(t, func(_ *testing.T, services []provider.Service) provider.Provider {
		return fake.NewFrom(services)
	})
}

// canceledOnly reports a cancelled context and misses an expired one.
type canceledOnly struct{ broken }

func (canceledOnly) ListServices(ctx context.Context, _ provider.Page) ([]provider.Service, string, error) {
	return nil, "", onlyCanceled(ctx)
}

func (canceledOnly) GetService(ctx context.Context, _ string) (provider.Service, error) {
	return provider.Service{}, onlyCanceled(ctx)
}

func onlyCanceled(ctx context.Context) error {
	if errors.Is(ctx.Err(), context.Canceled) {
		return ctx.Err()
	}
	return errors.New("boom")
}

func TestDeadlineCasesRejectACanceledOnlyProvider(t *testing.T) {
	for _, c := range cases {
		if strings.HasSuffix(c.name, "expired deadline") && c.check(canceledOnly{}) == nil {
			t.Errorf("%q accepted a provider that misses deadlines", c.name)
		}
	}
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
