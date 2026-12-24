package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"mime"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/api"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/httpmw"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
)

// spec is the parsed docs/openapi.json, the schemas of docs/schemas by file
// name, and the small validator the checks need. The validator supports exactly
// the keywords the description uses and fails on any other keyword.
type spec struct {
	root    map[string]any
	schemas map[string]map[string]any
}

// schemaKeyword reports whether k belongs to the fixed list of schema
// keywords the description uses and the validator understands.
func schemaKeyword(k string) bool {
	switch k {
	case "$ref", "type", "properties", "required", "items", "oneOf",
		"minimum", "maximum", "maxLength", "description", "title", "$schema", "deprecated":
		return true
	}
	return false
}

func loadSpec(t *testing.T) spec {
	t.Helper()
	docs := filepath.Join("..", "..", "docs")
	sp := spec{root: readJSON(t, filepath.Join(docs, "openapi.json")), schemas: map[string]map[string]any{}}
	if sp.root["openapi"] != "3.1.0" || keys(sp.root["paths"]) == nil {
		t.Fatalf("want an OpenAPI 3.1 document with paths, got %v", sp.root["openapi"])
	}
	files, err := filepath.Glob(filepath.Join(docs, "schemas", "*.json"))
	if err != nil || len(files) == 0 {
		t.Fatalf("no schema in docs/schemas: %v", err)
	}
	for _, f := range files {
		sp.schemas[filepath.Base(f)] = readJSON(t, f)
	}
	return sp
}

func readJSON(t *testing.T, file string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(file) //nolint:gosec // a file of this repository
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := json.Unmarshal(b, &v); err != nil {
		t.Fatalf("parse %s: %v", file, err)
	}
	return v
}

// keys returns v as a JSON object, or nil when it is not one. Reading and
// ranging over a nil map are no-ops, which keeps the lookups below short.
func keys(v any) map[string]any {
	m, _ := v.(map[string]any)
	return m
}

// list returns v as a JSON array, or nil when it is not one.
func list(v any) []any {
	a, _ := v.([]any)
	return a
}

// op returns the GET operation of a path. Every path has only this one: the
// 405 of the other methods is documented there too.
func (sp spec) op(path string) map[string]any {
	return keys(keys(keys(sp.root["paths"])[path])["get"])
}

// replay is one request sent to the router with the status the description
// documents for it. The recorded statuses are the ones the handlers and
// httpmw really produce.
type replay struct {
	name    string
	method  string
	path    string // request target, query included
	docPath string // path key in the description
	status  int    // documented status the router must answer
	prov    func(t *testing.T) provider.Provider
}

// panicking makes every route panic: health reads the name, the others call
// the provider.
type panicking struct{ provider.Provider }

func (panicking) Name() string { panic("test") }

func panics(*testing.T) provider.Provider { return panicking{} }

// limited is a path prefix that sends the replay through an empty bucket.
const limited = "limited:"

// answer sends the replay through the router and the middlewares that answer
// by themselves.
func (r replay) answer(t *testing.T) *httptest.ResponseRecorder {
	t.Helper()
	log := slog.New(slog.DiscardHandler)
	path, empty := strings.CutPrefix(r.path, limited)
	burst := 1
	if empty {
		burst = 0
	}
	h := httpmw.Chain(api.New(r.prov(t), log), httpmw.Recover(log),
		httpmw.RateLimit(httpmw.NewLimiter(0, burst, time.Now), "/health"))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(r.method, path, nil))
	return rec
}

func errProvider(err error) func(*testing.T) provider.Provider {
	return func(*testing.T) provider.Provider { return failing{err: err} }
}

func replayTable() []replay {
	return []replay{
		{"health ok", "GET", "/health", "/health", 200, fixtures},
		{"list array", "GET", "/api/v1/services", "/api/v1/services", 200, fixtures},
		{"list first page", "GET", "/api/v1/services?page_size=2", "/api/v1/services", 200, three},
		{"list last page", "GET", "/api/v1/services?page_size=2&page_token=2", "/api/v1/services", 200, three},
		{"bad page_size", "GET", "/api/v1/services?page_size=0", "/api/v1/services", 400, fixtures},
		{"token too long", "GET", "/api/v1/services?page_token=" + strings.Repeat("t", 513), "/api/v1/services", 400, fixtures},
		{"token rejected by provider", "GET", "/api/v1/services?page_size=1&page_token=zzz", "/api/v1/services", 400, fixtures},
		{"list not found", "GET", "/api/v1/services", "/api/v1/services", 404, errProvider(provider.ErrNotFound)},
		{"list timeout", "GET", "/api/v1/services", "/api/v1/services", 504, errProvider(context.DeadlineExceeded)},
		{"list upstream error", "GET", "/api/v1/services", "/api/v1/services", 502, errProvider(errors.New("upstream exploded"))},
		{"list cancelled", "GET", "/api/v1/services", "/api/v1/services", 503, errProvider(context.Canceled)},
		{"get url", "GET", "/api/v1/services/hello", "/api/v1/services/{name}", 200, fixtures},
		{"invalid name", "GET", "/api/v1/services/Bad_Name", "/api/v1/services/{name}", 400, fixtures},
		{"absent name", "GET", "/api/v1/services/absent", "/api/v1/services/{name}", 404, fixtures},
		{"get timeout", "GET", "/api/v1/services/hello", "/api/v1/services/{name}", 504, errProvider(context.DeadlineExceeded)},
		{"get upstream error", "GET", "/api/v1/services/hello", "/api/v1/services/{name}", 502, errProvider(errors.New("upstream exploded"))},
		{"get cancelled", "GET", "/api/v1/services/hello", "/api/v1/services/{name}", 503, errProvider(context.Canceled)},
		{"list limited", "GET", limited + "/api/v1/services", "/api/v1/services", 429, fixtures},
		{"get limited", "GET", limited + "/api/v1/services/hello", "/api/v1/services/{name}", 429, fixtures},
		{"health is not limited", "GET", limited + "/health", "/health", 200, fixtures},
		{"health panic", "GET", "/health", "/health", 500, panics},
		{"list panic", "GET", "/api/v1/services", "/api/v1/services", 500, panics},
		{"get panic", "GET", "/api/v1/services/hello", "/api/v1/services/{name}", 500, panics},
		{"post on health", "POST", "/health", "/health", 405, fixtures},
		{"post on list", "POST", "/api/v1/services", "/api/v1/services", 405, fixtures},
		{"delete on item", "DELETE", "/api/v1/services/hello", "/api/v1/services/{name}", 405, fixtures},
	}
}

func TestOpenAPIAnswersMatchDescription(t *testing.T) {
	sp := loadSpec(t)
	for _, tc := range replayTable() {
		t.Run(tc.name, func(t *testing.T) {
			rec := tc.answer(t)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want the replayed %d", rec.Code, tc.status)
			}
			if err := sp.checkDescription(rec, tc.method, tc.docPath); err != nil {
				t.Errorf("%v", err)
			}
		})
	}
}

// checkDescription is the single assertion of the table: the status is
// documented for that path and method, the content type is the documented
// one, and the body validates against the documented schema.
func (sp spec) checkDescription(rec *httptest.ResponseRecorder, method, path string) error {
	op := sp.op(path)
	if op == nil {
		return fmt.Errorf("%s %s is on a path without a GET operation", method, path)
	}
	resp := keys(keys(op["responses"])[strconv.Itoa(rec.Code)])
	if resp == nil {
		return fmt.Errorf("status %d is not documented for %s %s", rec.Code, method, path)
	}
	types := keys(resp["content"])
	if len(types) != 1 {
		return fmt.Errorf("%s %s %d: want one media type, got %d", method, path, rec.Code, len(types))
	}
	var media string
	var schema map[string]any
	for media = range types {
		schema = keys(keys(types[media])["schema"])
	}
	if schema == nil {
		return fmt.Errorf("no schema for %s %s %d", method, path, rec.Code)
	}
	got := rec.Header().Get("Content-Type")
	base, _, err := mime.ParseMediaType(got)
	if err != nil {
		return fmt.Errorf("content type %q: %w", got, err)
	}
	if base != media {
		return fmt.Errorf("content type %q, want the documented %q", got, media)
	}
	var v any
	if err := json.Unmarshal(rec.Body.Bytes(), &v); err != nil {
		return fmt.Errorf("body %q is not JSON: %w", rec.Body, err)
	}
	if err := sp.validate(schema, v); err != nil {
		return fmt.Errorf("body %s does not match %s %s %d: %w",
			strings.TrimSpace(rec.Body.String()), method, path, rec.Code, err)
	}
	return nil
}

// validate checks a decoded JSON value against a schema object. A keyword
// outside the fixed list is an error, so the description cannot drift into
// constructs this check does not understand.
func (sp spec) validate(schema map[string]any, v any) error {
	if schema == nil {
		return errors.New("validator: a schema must be a JSON object")
	}
	if err := knownKeywords(schema); err != nil {
		return err
	}
	if ref, ok := schema["$ref"].(string); ok {
		return sp.validate(sp.deref(ref), v)
	}
	for _, check := range []func() error{
		func() error { return sp.checkType(schema, v) },
		func() error { return sp.checkObject(schema, v) },
		func() error { return sp.checkArray(schema, v) },
		func() error { return sp.checkOneOf(schema, v) },
	} {
		if err := check(); err != nil {
			return err
		}
	}
	return nil
}

func knownKeywords(schema map[string]any) error {
	for k := range schema {
		if !schemaKeyword(k) {
			return fmt.Errorf("validator: unknown schema keyword %q", k)
		}
	}
	return nil
}

// deref returns the schema file a reference names: "schemas/x.json" from the
// description, "x.json" from another schema.
func (sp spec) deref(ref string) map[string]any {
	return sp.schemas[strings.TrimPrefix(ref, "schemas/")]
}

func (sp spec) checkType(schema map[string]any, v any) error {
	want, ok := schema["type"].(string)
	if !ok {
		return nil
	}
	switch want {
	case "object":
		_, ok = v.(map[string]any)
	case "array":
		_, ok = v.([]any)
	case "string":
		_, ok = v.(string)
	case "boolean":
		_, ok = v.(bool)
	case "number", "integer":
		n, isNum := v.(float64)
		ok = isNum && (want == "number" || n == float64(int64(n)))
	default:
		return fmt.Errorf("validator: unknown type %q in schema", want)
	}
	if !ok {
		return fmt.Errorf("value has kind %s, schema wants type %q", kind(v), want)
	}
	return nil
}

func kind(v any) string {
	switch v.(type) {
	case map[string]any:
		return "object"
	case []any:
		return "array"
	case string:
		return "string"
	case float64:
		return "number"
	case bool:
		return "boolean"
	case nil:
		return "null"
	}
	return "unknown"
}

// checkObject applies properties and required. A property the schema does not
// name is an error here, while the published schemas stay open: v1 may gain
// fields, and a client must ignore the ones it does not know.
func (sp spec) checkObject(schema map[string]any, v any) error {
	if schema["properties"] == nil && schema["required"] == nil {
		return nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("object keywords used on a value of kind %s", kind(v))
	}
	if err := checkRequired(schema["required"], obj); err != nil {
		return err
	}
	props := keys(schema["properties"])
	if props == nil && schema["properties"] != nil {
		return errors.New("validator: properties must be an object")
	}
	for name, val := range obj {
		sub, documented := props[name]
		if !documented {
			return fmt.Errorf("undocumented property %q", name)
		}
		if err := sp.validate(keys(sub), val); err != nil {
			return fmt.Errorf("property %q: %w", name, err)
		}
	}
	return nil
}

func checkRequired(raw any, obj map[string]any) error {
	if raw == nil {
		return nil
	}
	names, ok := raw.([]any)
	if !ok {
		return errors.New("validator: required must be an array of strings")
	}
	for _, e := range names {
		name, ok := e.(string)
		if !ok {
			return errors.New("validator: required entries must be strings")
		}
		if _, has := obj[name]; !has {
			return fmt.Errorf("missing required property %q", name)
		}
	}
	return nil
}

func (sp spec) checkArray(schema map[string]any, v any) error {
	raw, present := schema["items"]
	if !present {
		return nil
	}
	arr, ok := v.([]any)
	if !ok {
		return fmt.Errorf("items used on a value of kind %s", kind(v))
	}
	for i, e := range arr {
		if err := sp.validate(keys(raw), e); err != nil {
			return fmt.Errorf("item %d: %w", i, err)
		}
	}
	return nil
}

// checkOneOf follows JSON Schema: the value must match exactly one branch.
func (sp spec) checkOneOf(schema map[string]any, v any) error {
	raw, present := schema["oneOf"]
	if !present {
		return nil
	}
	branches, ok := raw.([]any)
	if !ok {
		return errors.New("validator: oneOf must be an array of schemas")
	}
	matches := 0
	for _, b := range branches {
		if err := sp.validate(keys(b), v); err == nil {
			matches++
		}
	}
	if matches != 1 {
		return fmt.Errorf("value matches %d oneOf branches, want exactly 1", matches)
	}
	return nil
}

// TestOpenAPIValidationRefusesDrift proves the check works: an undocumented
// status and an extra body field are both refused.
func TestOpenAPIValidationRefusesDrift(t *testing.T) {
	sp := loadSpec(t)

	// Undocumented status: the real health 200 answer recorded with 418.
	rec, _ := serve(t, fixtures(t), "GET", "/health")
	if err := sp.checkDescription(rec, "GET", "/health"); err != nil {
		t.Fatalf("the real health answer must pass: %v", err)
	}
	rec.Code = 418 // teapot, documented nowhere
	if err := sp.checkDescription(rec, "GET", "/health"); err == nil {
		t.Error("an undocumented status was accepted")
	}

	// Extra body field: the health answer with one field added.
	rec, _ = serve(t, fixtures(t), "GET", "/health")
	var body map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &body); err != nil {
		t.Fatalf("health body: %v", err)
	}
	body["extra"] = true
	edited, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("encode edited body: %v", err)
	}
	rec.Body = bytes.NewBuffer(edited)
	if err := sp.checkDescription(rec, "GET", "/health"); err == nil {
		t.Error("a body with an undocumented field was accepted")
	}
}

// documentedStatuses returns every path + method + status triple of the
// description, as keys of the form "get /health -> 200".
func (sp spec) documentedStatuses(t *testing.T) map[string]bool {
	t.Helper()
	out := map[string]bool{}
	for path, item := range keys(sp.root["paths"]) {
		for method, op := range keys(item) {
			resp := keys(op)["responses"]
			if resp == nil {
				t.Errorf("%s %s: operation without a responses object", method, path)
				continue
			}
			for status := range keys(resp) {
				out[method+" "+path+" -> "+status] = true
			}
		}
	}
	return out
}

func TestOpenAPIDocumentedStatusesAreAllReplayed(t *testing.T) {
	sp := loadSpec(t)
	documented := sp.documentedStatuses(t)
	replayed := map[string]bool{}
	for _, r := range replayTable() {
		key := "get " + r.docPath + " -> " + strconv.Itoa(r.status)
		if !documented[key] {
			t.Errorf("replay %q asserts %s, which the description does not document", r.name, key)
		}
		replayed[key] = true
	}
	for key := range documented {
		if !replayed[key] {
			t.Errorf("documented status %s is replayed by no case", key)
		}
	}
}

// TestOpenAPIUsesOnlyCheckedKeywords walks every schema of the description,
// including the parameter schemas no body check exercises, and fails on a
// keyword the validator does not know, a missing schema file or an unused one.
func TestOpenAPIUsesOnlyCheckedKeywords(t *testing.T) {
	sp := loadSpec(t)
	schemas := sp.allSchemas()
	if len(schemas) < 8 {
		t.Fatalf("the walk found %d schemas, the description has clearly more", len(schemas))
	}
	used := map[string]bool{}
	for name, s := range sp.schemas {
		for _, n := range nestedSchemas(s, nil) {
			if ref, _ := n["$ref"].(string); strings.Contains(ref, "/") {
				t.Errorf("docs/schemas/%s: %s must name a file of the same directory", name, ref)
			}
		}
	}
	for _, s := range sp.answerSchemas() {
		if ref, ok := s["$ref"].(string); ok && !strings.HasPrefix(ref, "schemas/") {
			t.Errorf("docs/openapi.json: %s must start with schemas/", ref)
		}
	}
	for _, s := range schemas {
		if err := knownKeywords(s); err != nil {
			t.Error(err)
		}
		if ref, ok := s["$ref"].(string); ok {
			used[strings.TrimPrefix(ref, "schemas/")] = true
			if sp.deref(ref) == nil {
				t.Errorf("%s does not exist", ref)
			}
		}
	}
	for name := range sp.schemas {
		if !used[name] {
			t.Errorf("docs/schemas/%s is referenced by nothing", name)
		}
	}
}

// allSchemas collects the schema objects of the document, by position.
func (sp spec) allSchemas() []map[string]any {
	out := sp.answerSchemas()
	for _, s := range sp.schemas {
		out = nestedSchemas(s, out)
	}
	return out
}

// answerSchemas collects the schemas written in docs/openapi.json itself.
func (sp spec) answerSchemas() []map[string]any {
	var out []map[string]any
	for _, item := range keys(sp.root["paths"]) {
		op := keys(keys(item)["get"])
		for _, p := range list(op["parameters"]) {
			out = nestedSchemas(keys(p)["schema"], out)
		}
		for _, r := range keys(op["responses"]) {
			for _, media := range keys(keys(r)["content"]) {
				out = nestedSchemas(keys(media)["schema"], out)
			}
		}
	}
	return out
}

// nestedSchemas adds a schema and the schemas it holds.
func nestedSchemas(v any, out []map[string]any) []map[string]any {
	m := keys(v)
	if m == nil {
		return out
	}
	out = append(out, m)
	for _, s := range keys(m["properties"]) {
		out = nestedSchemas(s, out)
	}
	for _, s := range list(m["oneOf"]) {
		out = nestedSchemas(s, out)
	}
	return nestedSchemas(m["items"], out)
}

// parameter returns the documented schema of a query parameter of the list.
func (sp spec) parameter(t *testing.T, name string) map[string]any {
	t.Helper()
	for _, p := range list(sp.op("/api/v1/services")["parameters"]) {
		if keys(p)["name"] == name {
			return keys(keys(p)["schema"])
		}
	}
	t.Fatalf("parameter %s is not documented", name)
	return nil
}

func TestOpenAPIParameterBounds(t *testing.T) {
	sp := loadSpec(t)
	size, token := sp.parameter(t, "page_size"), sp.parameter(t, "page_token")
	low, _ := size["minimum"].(float64)
	high, _ := size["maximum"].(float64)
	longest, _ := token["maxLength"].(float64)
	tests := []struct {
		query string
		value string
		want  string // fixed message, empty for 200
	}{
		{"page_size", strconv.Itoa(int(low)), ""},
		{"page_size", strconv.Itoa(int(low) - 1), "invalid page_size"},
		{"page_size", strconv.Itoa(int(high)), ""},
		{"page_size", strconv.Itoa(int(high) + 1), "invalid page_size"},
		{"page_token", strings.Repeat("0", int(longest)-1) + "1", ""},
		{"page_token", strings.Repeat("0", int(longest)) + "1", "invalid page_token"},
	}
	for _, tc := range tests {
		rec, _ := serve(t, fixtures(t), "GET", "/api/v1/services?"+tc.query+"="+tc.value)
		if ok := rec.Code == 200; ok != (tc.want == "") || !strings.Contains(rec.Body.String(), tc.want) {
			t.Errorf("%s with %d characters: %d %s", tc.query, len(tc.value), rec.Code, rec.Body)
		}
	}
}
