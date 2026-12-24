package httpmw

import (
	"log/slog"
	"net/http"
	"time"
)

// AccessLog writes one structured line per request: method, path, status and
// duration. It records no client address, header value or query string. It is
// also the middleware that reads the trace ID from HeaderTrace: when the
// header is valid, this line carries a trace attribute and the ID is stored
// in the request context, so that the later logs of the same request can be
// joined.
func AccessLog(log *slog.Logger, now func() time.Time) Middleware {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			trace, r := withTrace(r)
			start := now()
			rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
			next.ServeHTTP(rec, r)
			fields := []any{"method", r.Method, "path", r.URL.Path, "status", rec.status,
				"duration_ms", now().Sub(start).Milliseconds()}
			if trace != "" {
				fields = append(fields, "trace", trace)
			}
			log.InfoContext(r.Context(), "request", fields...)
		})
	}
}
