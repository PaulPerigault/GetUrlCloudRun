// Package api is the HTTP surface of the service: routes and handlers that
// translate provider results into JSON. Errors are logged in full on the
// server and reduced to a fixed message for the client.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/httpmw"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
)

// Server answers the HTTP API on top of a provider.
type Server struct {
	provider provider.Provider
	log      *slog.Logger
}

// New returns the router. It serves:
//
//	GET /health
//	GET /api/v1/services, optionally with page_size and page_token
//	GET /api/v1/services/{name}
func New(p provider.Provider, log *slog.Logger) http.Handler {
	s := &Server{provider: p, log: log}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /health", s.health)
	mux.HandleFunc("GET /api/v1/services", s.list)
	mux.HandleFunc("GET /api/v1/services/{name}", s.get)
	// Same paths without a method: any other method gets 405 (the method
	// patterns above are more specific, so GET never reaches these).
	for _, path := range []string{"/health", "/api/v1/services", "/api/v1/services/{name}"} {
		mux.HandleFunc(path, methodNotAllowed)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, _ *http.Request) {
		httpmw.Error(w, http.StatusNotFound, "not found")
	})
	return mux
}

func methodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", http.MethodGet)
	httpmw.Error(w, http.StatusMethodNotAllowed, "method not allowed")
}

func (s *Server) health(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok", "provider": s.provider.Name()})
}

// maxPageTokenLen bounds the length of an opaque page token accepted in the
// query string. Real tokens are far shorter.
const maxPageTokenLen = 512

// pageFrom parses page_size and page_token. message is the fixed answer to the
// client when a parameter is malformed or out of bounds. The page has a size as
// soon as one parameter is present, even empty.
func pageFrom(rawQuery string) (page provider.Page, message string) {
	q, err := url.ParseQuery(rawQuery)
	if err != nil {
		return provider.Page{}, "invalid query string"
	}
	page.Token = q.Get("page_token")
	if len(page.Token) > maxPageTokenLen {
		return provider.Page{}, "invalid page_token"
	}
	if q.Has("page_token") {
		page.Size = provider.MaxPageSize
	}
	if q.Has("page_size") {
		n, err := strconv.Atoi(q.Get("page_size"))
		if err != nil || n < 1 || n > provider.MaxPageSize {
			return provider.Page{}, "invalid page_size"
		}
		page.Size = n
	}
	return page, ""
}

// pageResponse is the envelope returned when a pagination parameter is given.
type pageResponse struct {
	Services      []provider.Service `json:"services"`
	NextPageToken string             `json:"next_page_token,omitempty"`
}

func (s *Server) list(w http.ResponseWriter, r *http.Request) {
	page, message := pageFrom(r.URL.RawQuery)
	if message != "" {
		httpmw.Error(w, http.StatusBadRequest, message)
		return
	}
	services, next, err := s.provider.ListServices(r.Context(), page)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if services == nil {
		services = []provider.Service{} // encode [] rather than null
	}
	if page.Size == 0 {
		writeJSON(w, http.StatusOK, services) // the shape without pagination, frozen for all of v1
		return
	}
	writeJSON(w, http.StatusOK, pageResponse{Services: services, NextPageToken: next})
}

func (s *Server) get(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if !provider.ValidName(name) {
		httpmw.Error(w, http.StatusBadRequest, "invalid service name")
		return
	}
	svc, err := s.provider.GetService(r.Context(), name)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"url": svc.URL})
}

// fail logs err and answers with a generic message chosen by its kind. Each
// server log line carries the trace attribute of the request when the access
// log middleware put one in the context.
func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	log := s.log
	if trace := httpmw.TraceID(r.Context()); trace != "" {
		log = log.With("trace", trace)
	}
	switch {
	case errors.Is(err, provider.ErrNotFound):
		httpmw.Error(w, http.StatusNotFound, "service not found")
	case errors.Is(err, provider.ErrInvalidToken):
		log.WarnContext(r.Context(), "page token refused", "path", r.URL.Path, "error", err)
		httpmw.Error(w, http.StatusBadRequest, "invalid page_token")
	case errors.Is(err, context.DeadlineExceeded):
		log.WarnContext(r.Context(), "upstream timeout", "path", r.URL.Path, "error", err)
		httpmw.Error(w, http.StatusGatewayTimeout, "upstream timeout")
	case errors.Is(err, context.Canceled):
		httpmw.Error(w, http.StatusServiceUnavailable, "request cancelled")
	default:
		log.ErrorContext(r.Context(), "provider error", "path", r.URL.Path, "error", err)
		httpmw.Error(w, http.StatusBadGateway, "upstream error")
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
