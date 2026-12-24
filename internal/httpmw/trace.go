package httpmw

import (
	"context"
	"net/http"
	"strings"
)

// HeaderTrace is the request header set by Cloud Run to correlate traces.
const HeaderTrace = "X-Cloud-Trace-Context"

type traceKey struct{}

// TraceID returns the trace ID stored in ctx, or "" when there is none.
func TraceID(ctx context.Context) string {
	id, _ := ctx.Value(traceKey{}).(string)
	return id
}

// withTrace extracts the validated trace ID from the request header and
// returns it with a request whose context carries it. Malformed headers leave
// the request unchanged and yield an empty ID.
func withTrace(r *http.Request) (string, *http.Request) {
	id := parseTraceID(r.Header.Get(HeaderTrace))
	if id == "" {
		return "", r
	}
	return id, r.WithContext(context.WithValue(r.Context(), traceKey{}, id))
}

func parseTraceID(header string) string {
	id := header
	if i := strings.IndexAny(id, "/;"); i >= 0 {
		id = id[:i]
	}
	if len(id) != 32 || !isLowerHex(id) {
		return ""
	}
	return id
}

func isLowerHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
