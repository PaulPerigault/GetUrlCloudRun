package api_test

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/api"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/httpmw"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/fake"
)

// failing is a provider whose every call returns err.
type failing struct{ err error }

func (f failing) Name() string { return "failing" }
func (f failing) ListServices(context.Context, provider.Page) ([]provider.Service, string, error) {
	return nil, "", f.err
}
func (f failing) GetService(context.Context, string) (provider.Service, error) {
	return provider.Service{}, f.err
}

func serve(t *testing.T, p provider.Provider, method, path string) (*httptest.ResponseRecorder, string) {
	t.Helper()
	var logs bytes.Buffer
	h := api.New(p, slog.New(slog.NewJSONHandler(&logs, nil)))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec, logs.String()
}

func fixtures(t *testing.T) provider.Provider {
	t.Helper()
	return fake.NewFrom([]provider.Service{
		{Name: "hello", URL: "https://hello.example"},
		{Name: "catalog", URL: "https://catalog.example"},
	})
}

func three(t *testing.T) provider.Provider {
	t.Helper()
	return fake.NewFrom([]provider.Service{
		{Name: "a1", URL: "https://a1"},
		{Name: "b2", URL: "https://b2"},
		{Name: "c3", URL: "https://c3"},
	})
}

// recording keeps the last provider.Page it received.
type recording struct {
	provider.Provider
	got provider.Page
}

func (r *recording) ListServices(ctx context.Context, page provider.Page) ([]provider.Service, string, error) {
	r.got = page
	return r.Provider.ListServices(ctx, page)
}

func TestRoutes(t *testing.T) {
	tests := []struct {
		name       string
		method     string
		path       string
		wantStatus int
		wantBody   string
	}{
		{"health", "GET", "/health", 200, `{"provider":"fake","status":"ok"}`},
		{"list", "GET", "/api/v1/services", 200,
			`[{"name":"catalog","url":"https://catalog.example"},{"name":"hello","url":"https://hello.example"}]`},
		{"get by name", "GET", "/api/v1/services/hello", 200, `{"url":"https://hello.example"}`},
		{"unknown name", "GET", "/api/v1/services/absent", 404, `{"error":"service not found"}`},
		{"invalid name", "GET", "/api/v1/services/Bad_Name", 400, `{"error":"invalid service name"}`},
		{"unknown route", "GET", "/nope", 404, `{"error":"not found"}`},
		{"post refused", "POST", "/api/v1/services", 405, `{"error":"method not allowed"}`},
		{"delete refused on item", "DELETE", "/api/v1/services/hello", 405, `{"error":"method not allowed"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := serve(t, fixtures(t), tc.method, tc.path)
			if rec.Code != tc.wantStatus {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantStatus)
			}
			if tc.wantBody != "" && strings.TrimSpace(rec.Body.String()) != tc.wantBody {
				t.Errorf("body = %q, want %q", strings.TrimSpace(rec.Body.String()), tc.wantBody)
			}
		})
	}
}

func TestJSONHeaders(t *testing.T) {
	rec, _ := serve(t, fixtures(t), "GET", "/api/v1/services")
	for k, want := range map[string]string{
		"Content-Type":           "application/json; charset=utf-8",
		"Cache-Control":          "no-store",
		"X-Content-Type-Options": "nosniff",
	} {
		if got := rec.Header().Get(k); got != want {
			t.Errorf("%s = %q, want %q", k, got, want)
		}
	}
}

func TestEmptyListIsAnArrayNotNull(t *testing.T) {
	rec, _ := serve(t, fake.NewFrom(nil), "GET", "/api/v1/services")
	if strings.TrimSpace(rec.Body.String()) != "[]" {
		t.Errorf("body = %q, want []", rec.Body.String())
	}
}

func TestPaginationKeepsTheOldShapeWithoutParameters(t *testing.T) {
	resp, _ := serve(t, three(t), "GET", "/api/v1/services")
	want := `[{"name":"a1","url":"https://a1"},{"name":"b2","url":"https://b2"},{"name":"c3","url":"https://c3"}]`
	if got := strings.TrimSpace(resp.Body.String()); got != want {
		t.Errorf("body = %q, want %q", got, want)
	}
}

func TestPaginationPagesAndToken(t *testing.T) {
	tests := []struct {
		name     string
		query    string
		wantBody string
	}{
		{"first page", "page_size=2",
			`{"services":[{"name":"a1","url":"https://a1"},{"name":"b2","url":"https://b2"}],"next_page_token":"2"}`},
		{"last page", "page_size=2&page_token=2",
			`{"services":[{"name":"c3","url":"https://c3"}]}`},
		{"token without a size", "page_token=1",
			`{"services":[{"name":"b2","url":"https://b2"},{"name":"c3","url":"https://c3"}]}`},
		{"empty token", "page_token=",
			`{"services":[{"name":"a1","url":"https://a1"},{"name":"b2","url":"https://b2"},{"name":"c3","url":"https://c3"}]}`},
		{"page beyond the end", "page_size=2&page_token=9", `{"services":[]}`},
		{"page_size at max", "page_size=200",
			`{"services":[{"name":"a1","url":"https://a1"},{"name":"b2","url":"https://b2"},{"name":"c3","url":"https://c3"}]}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, _ := serve(t, three(t), "GET", "/api/v1/services?"+tc.query)
			if resp.Code != 200 {
				t.Fatalf("status = %d, want 200", resp.Code)
			}
			if got := strings.TrimSpace(resp.Body.String()); got != tc.wantBody {
				t.Errorf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}
}

func TestPaginationRejectsBadParameters(t *testing.T) {
	tests := []struct {
		name     string
		query    string
		wantBody string
	}{
		{"zero", "page_size=0", `{"error":"invalid page_size"}`},
		{"negative", "page_size=-1", `{"error":"invalid page_size"}`},
		{"above max", "page_size=201", `{"error":"invalid page_size"}`},
		{"empty size", "page_size=", `{"error":"invalid page_size"}`},
		{"bad escape", "page_size=%zz", `{"error":"invalid query string"}`},
		{"semicolon", "page_size=201;", `{"error":"invalid query string"}`},
		{"not a number", "page_size=two", `{"error":"invalid page_size"}`},
		{"huge", "page_size=99999999999999999999", `{"error":"invalid page_size"}`},
		{"token too long", "page_token=" + strings.Repeat("t", 513), `{"error":"invalid page_token"}`},
		{"token rejected by the provider", "page_size=1&page_token=zzz", `{"error":"invalid page_token"}`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			resp, _ := serve(t, fixtures(t), "GET", "/api/v1/services?"+tc.query)
			if resp.Code != 400 {
				t.Fatalf("status = %d, want 400", resp.Code)
			}
			if got := strings.TrimSpace(resp.Body.String()); got != tc.wantBody {
				t.Errorf("body = %q, want %q", got, tc.wantBody)
			}
		})
	}
}

func TestPaginationPassesThePageToTheProvider(t *testing.T) {
	rec := &recording{Provider: three(t)}
	serve(t, rec, "GET", "/api/v1/services?page_size=2&page_token=1")
	if rec.got != (provider.Page{Size: 2, Token: "1"}) {
		t.Errorf("provider received %+v, want {Size:2 Token:1}", rec.got)
	}
}

func TestErrorsAreGenericForClientsAndDetailedInLogs(t *testing.T) {
	secret := "rpc error: code = Internal desc = projects/my-secret-project exploded"
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantBody   string
		wantLogged bool
	}{
		{"generic failure", errors.New(secret), 502, `{"error":"upstream error"}`, true},
		{"deadline", context.DeadlineExceeded, 504, `{"error":"upstream timeout"}`, true},
		{"cancelled", context.Canceled, 503, `{"error":"request cancelled"}`, false},
		{"not found from provider", provider.ErrNotFound, 404, `{"error":"service not found"}`, false},
	}
	for _, tc := range tests {
		for _, path := range []string{"/api/v1/services", "/api/v1/services/hello"} {
			t.Run(tc.name+" "+path, func(t *testing.T) {
				rec, logs := serve(t, failing{err: tc.err}, "GET", path)
				if rec.Code != tc.wantStatus || strings.TrimSpace(rec.Body.String()) != tc.wantBody {
					t.Errorf("got %d %q, want %d %q", rec.Code, rec.Body.String(), tc.wantStatus, tc.wantBody)
				}
				if strings.Contains(rec.Body.String(), "my-secret-project") {
					t.Error("provider error text leaked to the client")
				}
				if tc.wantLogged && !strings.Contains(logs, "path") {
					t.Errorf("error not logged server side: %q", logs)
				}
			})
		}
	}
}

func TestProviderDetailIsLoggedOnGenericFailure(t *testing.T) {
	_, logs := serve(t, failing{err: errors.New("boom detail")}, "GET", "/api/v1/services")
	if !strings.Contains(logs, "boom detail") {
		t.Errorf("log = %q, want the provider error", logs)
	}
}

func TestErrorLogCarriesTrace(t *testing.T) {
	const id = "4bf92f3577b34da6a3ce929d0e0e4736"
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	h := httpmw.AccessLog(logger, time.Now)(api.New(failing{err: errors.New("boom upstream")}, logger))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/services?token=abc", nil)
	req.Header.Set(httpmw.HeaderTrace, id+"/0000000000000001;o=1")
	req.Header.Set("Authorization", "abc")
	req.Header.Set("Cookie", "session=xyz")
	h.ServeHTTP(httptest.NewRecorder(), req)
	line := logs.String()
	if n := strings.Count(line, `"trace":"`+id+`"`); n != 2 {
		t.Errorf("the provider error and the access line must carry the trace, got %d: %q", n, line)
	}
	for _, leak := range []string{"abc", "token", "o=1", ";", "Cookie", "session", "xyz"} {
		if strings.Contains(line, leak) {
			t.Errorf("query string or header part leaked into the logs: %q", line)
		}
	}
}

func TestMalformedTraceIsIgnoredEverywhere(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, nil))
	h := httpmw.AccessLog(logger, time.Now)(api.New(failing{err: errors.New("boom")}, logger))
	req := httptest.NewRequest(http.MethodGet, "/api/v1/services", nil)
	req.Header.Set(httpmw.HeaderTrace, "not-a-trace")
	h.ServeHTTP(httptest.NewRecorder(), req)
	if line := logs.String(); strings.Contains(line, "trace") || strings.Contains(line, "not-a-trace") {
		t.Errorf("malformed trace must not appear in logs: %q", line)
	}
}
