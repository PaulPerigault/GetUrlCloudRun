package app

import (
	"testing"
	"time"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/config"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/cache"
)

func TestCacheTTLEnablesTheCache(t *testing.T) {
	for _, tc := range []struct {
		ttl    time.Duration
		cached bool
	}{{0, false}, {time.Second, true}} {
		prov, closeProv, err := newProvider(t.Context(), config.Config{Provider: config.ProviderFake, CacheTTL: tc.ttl})
		if err != nil {
			t.Fatal(err)
		}
		closeProv()
		if _, cached := prov.(*cache.Cache); cached != tc.cached {
			t.Errorf("CACHE_TTL=%s: cached = %v, want %v", tc.ttl, cached, tc.cached)
		}
	}
}
