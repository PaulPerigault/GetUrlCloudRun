package main

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

const fakeToken = "fake.identity.token.value"

func TestRunSendsAudienceAndBearerToken(t *testing.T) {
	svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if want := "Bearer " + fakeToken; r.Header.Get("Authorization") != want {
			t.Errorf("service Authorization = %q, want %q", r.Header.Get("Authorization"), want)
		}
		if r.URL.Path != apiPath {
			t.Errorf("service path = %q, want %q", r.URL.Path, apiPath)
		}
		_, _ = io.WriteString(w, `{"services":[]}`)
	}))
	defer svc.Close()
	meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.URL.Query().Get("audience"); got != svc.URL {
			t.Errorf("metadata audience = %q, want %q", got, svc.URL)
		}
		if got := r.Header.Get("Metadata-Flavor"); got != "Google" {
			t.Errorf("Metadata-Flavor = %q, want %q", got, "Google")
		}
		_, _ = io.WriteString(w, fakeToken)
	}))
	defer meta.Close()

	var out strings.Builder
	cfg := config{MetaURL: meta.URL, ServiceURL: svc.URL}
	if err := run(context.Background(), http.DefaultClient, cfg, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), `"services"`) {
		t.Errorf("output = %q, want the service body", out.String())
	}
}

func TestErrorsNameStepWithoutToken(t *testing.T) {
	tests := []struct {
		name       string
		metaStatus int
		svcStatus  int
		want       string
	}{
		{"metadata answers 404", http.StatusNotFound, http.StatusOK, "metadata"},
		{"service answers 403", http.StatusOK, http.StatusForbidden, "service"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			meta := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.metaStatus)
				if tt.metaStatus == http.StatusOK {
					_, _ = io.WriteString(w, fakeToken)
				}
			}))
			defer meta.Close()
			svc := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(tt.svcStatus)
			}))
			defer svc.Close()

			cfg := config{MetaURL: meta.URL, ServiceURL: svc.URL}
			err := run(context.Background(), http.DefaultClient, cfg, io.Discard)
			if err == nil {
				t.Fatal("want an error, got nil")
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %q, want it to name %q", err, tt.want)
			}
			if strings.Contains(err.Error(), fakeToken) {
				t.Errorf("error leaks the token: %q", err)
			}
		})
	}
}
