package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
)

// spec is the parsed docs/openapi.json with the small schema validator the
// checks need. The validator supports exactly the keywords the description
// uses and fails on any other keyword.
type spec struct{ root map[string]any }

// schemaKeyword reports whether k belongs to the fixed list of schema
// keywords the description uses and the validator understands.
func schemaKeyword(k string) bool {
	switch k {
	case "$ref", "type", "properties", "required", "additionalProperties",
		"items", "oneOf", "minimum", "maximum", "maxLength", "description":
		return true
	}
	return false
}

// schemaMarker reports whether k is a keyword only schema objects use. The
// markers exclude description and required, which also appear in response and
// parameter objects and would make the walk see a schema where there is none.
func schemaMarker(k string) bool {
	switch k {
	case "$ref", "type", "properties", "items", "oneOf",
		"additionalProperties", "minimum", "maximum", "maxLength":
		return true
	}
	return false
}

func loadSpec(t *testing.T) spec {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("..", "..", "docs", "openapi.json"))
	if err != nil {
		t.Fatalf("read docs/openapi.json: %v", err)
	}
	var root map[string]any
	if err := json.Unmarshal(b, &root); err != nil {
		t.Fatalf("parse docs/openapi.json: %v", err)
	}
	if root["openapi"] != "3.1.0" || keys(root["paths"]) == nil {
		t.Fatalf("want an OpenAPI 3.1 document with paths, got %v", root["openapi"])
	}
	return spec{root: root}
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
// httpmw really produce, read from internal/api/api.go.
type replay struct {
	name    string
	method  string
	path    string // request target, query included
	docPath string // path key in the description
	status  int    // documented status the router must answer
	prov    func(t *testing.T) provider.Provider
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
		{"post on health", "POST", "/health", "/health", 405, fixtures},
		{"post on list", "POST", "/api/v1/services", "/api/v1/services", 405, fixtures},
		{"delete on item", "DELETE", "/api/v1/services/hello", "/api/v1/services/{name}", 405, fixtures},
	}
}

func TestOpenAPIAnswersMatchDescription(t *testing.T) {
	sp := loadSpec(t)
	for _, tc := range replayTable() {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := serve(t, tc.prov(t), tc.method, tc.path)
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
		func() error { return sp.checkString(schema, v) },
		func() error { return sp.checkNumber(schema, v) },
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

func (sp spec) deref(ref string) map[string]any {
	const prefix = "#/components/schemas/"
	if !strings.HasPrefix(ref, prefix) {
		return nil
	}
	return keys(keys(keys(sp.root["components"])["schemas"])[strings.TrimPrefix(ref, prefix)])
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

// checkObject applies properties, required and additionalProperties.
func (sp spec) checkObject(schema map[string]any, v any) error {
	if schema["properties"] == nil && schema["required"] == nil && schema["additionalProperties"] == nil {
		return nil
	}
	obj, ok := v.(map[string]any)
	if !ok {
		return fmt.Errorf("object keywords used on a value of kind %s", kind(v))
	}
	if err := checkRequired(schema["required"], obj); err != nil {
		return err
	}
	open, isBool := schema["additionalProperties"].(bool)
	if schema["additionalProperties"] != nil && !isBool {
		return errors.New("validator: additionalProperties must be true or false")
	}
	props := keys(schema["properties"])
	if props == nil && schema["properties"] != nil {
		return errors.New("validator: properties must be an object")
	}
	for name, val := range obj {
		sub, documented := props[name]
		if !documented {
			if isBool && !open {
				return fmt.Errorf("undocumented property %q", name)
			}
			continue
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

func (sp spec) checkString(schema map[string]any, v any) error {
	raw, present := schema["maxLength"]
	if !present {
		return nil
	}
	limit, ok := raw.(float64)
	if !ok {
		return errors.New("validator: maxLength must be a number")
	}
	s, isStr := v.(string)
	if !isStr {
		return fmt.Errorf("maxLength used on a value of kind %s", kind(v))
	}
	if n := len([]rune(s)); float64(n) > limit {
		return fmt.Errorf("string of %d characters is above maxLength %v", n, limit)
	}
	return nil
}

func (sp spec) checkNumber(schema map[string]any, v any) error {
	low, hasLow := schema["minimum"]
	high, hasHigh := schema["maximum"]
	if !hasLow && !hasHigh {
		return nil
	}
	f, isNum := v.(float64)
	if !isNum {
		return fmt.Errorf("number keywords used on a value of kind %s", kind(v))
	}
	if hasLow {
		limit, ok := low.(float64)
		if !ok {
			return errors.New("validator: minimum must be a number")
		}
		if f < limit {
			return fmt.Errorf("number %v is below minimum %v", f, limit)
		}
	}
	if hasHigh {
		limit, ok := high.(float64)
		if !ok {
			return errors.New("validator: maximum must be a number")
		}
		if f > limit {
			return fmt.Errorf("number %v is above maximum %v", f, limit)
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
// keyword the validator does not know.
func TestOpenAPIUsesOnlyCheckedKeywords(t *testing.T) {
	sp := loadSpec(t)
	schemas := allSchemas(sp.root)
	if len(schemas) < 8 {
		t.Fatalf("the walk found %d schemas, the description has clearly more", len(schemas))
	}
	for _, s := range schemas {
		if err := knownKeywords(s); err != nil {
			t.Error(err)
		}
	}
}

// allSchemas collects the schema objects of the document.
func allSchemas(root map[string]any) []map[string]any {
	var out []map[string]any
	out = walkSchemas(keys(root["paths"]), out)
	return walkSchemas(keys(root["components"]), out)
}

// walkSchemas visits every node below v. A node is a schema when it carries a
// keyword of the fixed list, which tells it apart from path items, operations
// and responses, none of which use one.
func walkSchemas(v any, out []map[string]any) []map[string]any {
	if arr := list(v); arr != nil {
		for _, e := range arr {
			out = walkSchemas(e, out)
		}
		return out
	}
	m := keys(v)
	if m == nil {
		return out
	}
	if isSchema(m) {
		out = append(out, m)
	}
	for _, child := range mapValues(m) {
		out = walkSchemas(child, out)
	}
	return out
}

// isSchema reports whether the object carries a marker keyword.
func isSchema(m map[string]any) bool {
	for k := range m {
		if schemaMarker(k) {
			return true
		}
	}
	return false
}

func mapValues(m map[string]any) []any {
	out := make([]any, 0, len(m))
	for _, v := range m {
		out = append(out, v)
	}
	return out
}
