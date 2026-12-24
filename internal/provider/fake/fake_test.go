package fake_test

import (
	"context"
	"testing"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/fake"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/providertest"
)

func TestNewLoadsSortedFixtures(t *testing.T) {
	p, err := fake.New()
	if err != nil {
		t.Fatal(err)
	}
	got, err := p.ListServices(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 5 {
		t.Fatalf("got %d services, want 5", len(got))
	}
	for i := 1; i < len(got); i++ {
		if got[i-1].Name >= got[i].Name {
			t.Errorf("not sorted: %q before %q", got[i-1].Name, got[i].Name)
		}
	}
	if p.Name() != "fake" {
		t.Errorf("Name() = %q", p.Name())
	}
}

func TestContract(t *testing.T) {
	providertest.Run(t, func(_ *testing.T, services []provider.Service) provider.Provider {
		return fake.NewFrom(services)
	})
}

func TestListReturnsCopy(t *testing.T) {
	p := fake.NewFrom([]provider.Service{{Name: "a", URL: "u"}})
	first, _ := p.ListServices(context.Background())
	first[0].URL = "mutated"
	second, _ := p.ListServices(context.Background())
	if second[0].URL != "u" {
		t.Error("caller mutation leaked into the provider")
	}
}
