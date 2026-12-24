package fake_test

import (
	"context"
	"errors"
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
	got, _, err := p.ListServices(context.Background(), provider.Page{})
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
	first, _, _ := p.ListServices(context.Background(), provider.Page{})
	first[0].URL = "mutated"
	second, _, _ := p.ListServices(context.Background(), provider.Page{})
	if second[0].URL != "u" {
		t.Error("caller mutation leaked into the provider")
	}
}

func TestListPagesAreBounded(t *testing.T) {
	p := fake.NewFrom(threeFixtures())
	tests := []struct {
		name     string
		page     provider.Page
		want     []string
		wantNext string
	}{
		{"no page returns all", provider.Page{}, []string{"a1", "b2", "c3"}, ""},
		{"first page", provider.Page{Size: 2}, []string{"a1", "b2"}, "2"},
		{"last page", provider.Page{Size: 2, Token: "2"}, []string{"c3"}, ""},
		{"page beyond the end", provider.Page{Size: 2, Token: "9"}, nil, ""},
		{"size larger than the list", provider.Page{Size: 10}, []string{"a1", "b2", "c3"}, ""},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, next, err := p.ListServices(context.Background(), tc.page)
			if err != nil {
				t.Fatal(err)
			}
			if next != tc.wantNext {
				t.Errorf("token = %q, want %q", next, tc.wantNext)
			}
			if len(got) != len(tc.want) {
				t.Fatalf("got %v, want %v", names(got), tc.want)
			}
			for i, name := range tc.want {
				if got[i].Name != name {
					t.Errorf("item %d = %q, want %q", i, got[i].Name, name)
				}
			}
		})
	}
}

func TestListRejectsUnknownToken(t *testing.T) {
	p := fake.NewFrom(threeFixtures())
	tests := []struct {
		token   string
		wantErr bool
	}{
		{"zzz", true},
		{"-1", true},
		{"1e2", true},
		{"99999", false}, // out of range but well formed: an empty last page
	}
	for _, tc := range tests {
		_, next, err := p.ListServices(context.Background(), provider.Page{Size: 1, Token: tc.token})
		if tc.wantErr {
			if !errors.Is(err, provider.ErrInvalidToken) {
				t.Errorf("token %q: err = %v, want provider.ErrInvalidToken", tc.token, err)
			}
			continue
		}
		if err != nil {
			t.Errorf("token %q: err = %v, want no error", tc.token, err)
		}
		if next != "" {
			t.Errorf("token %q: next = %q, want empty", tc.token, next)
		}
	}
}

func threeFixtures() []provider.Service {
	return []provider.Service{
		{Name: "c3", URL: "https://c3"},
		{Name: "a1", URL: "https://a1"},
		{Name: "b2", URL: "https://b2"},
	}
}

func names(services []provider.Service) []string {
	var out []string
	for _, s := range services {
		out = append(out, s.Name)
	}
	return out
}
