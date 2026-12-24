package main

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// The module paths of the default tools/go.mod written by writePins.
const (
	golangciMod = "github.com/golangci/golangci-lint2/cmd/golangci-lint"
	gofumptMod  = "mvdan.cc/gofumpt"
)

// lockFileContent is a minimal .terraform.lock.hcl holding the google
// provider pin.
const lockFileContent = `provider "registry.opentofu.org/hashicorp/google" {
  version = "7.5.0"
}
`

// writeFile creates path with content, making the parent directories.
func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o750); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

// toolLine is one module pinned by tools/go.mod, with its require version.
type toolLine struct {
	mod     string
	version string
}

// defaultTools matches the tools pinned in the repository tools/go.mod.
func defaultTools() []toolLine {
	return []toolLine{
		{golangciMod, "v1.0.0"},
		{gofumptMod, "v1.0.0"},
	}
}

// toolsModContent renders a tools/go.mod requiring and tooling mods, in the
// given order, which is the order of the report rows.
func toolsModContent(mods []toolLine) string {
	var b strings.Builder
	b.WriteString("module example.com/tools\n\ngo 1.25.0\n\nrequire (\n")
	for _, m := range mods {
		fmt.Fprintf(&b, "\t%s %s\n", m.mod, m.version)
	}
	b.WriteString(")\n\ntool (\n")
	for _, m := range mods {
		fmt.Fprintf(&b, "\t%s\n", m.mod)
	}
	b.WriteString(")\n")
	return b.String()
}

// writePins writes the five pin files of dir, all up to date with the
// versions served after setDefaults.
func writePins(t *testing.T, dir string) {
	t.Helper()
	writeFile(t, filepath.Join(dir, "go.mod"), "module example.com/repo\n\ngo 1.25.0\ntoolchain go1.99.0\n")
	writeFile(t, filepath.Join(dir, "tools", "go.mod"), toolsModContent(defaultTools()))
	writeFile(t, filepath.Join(dir, "infra", ".opentofu-version"), "1.11.0\n")
	writeFile(t, filepath.Join(dir, "infra", ".terraform.lock.hcl"), lockFileContent)
	writeFile(t, filepath.Join(dir, "Taskfile.yml"), "variables:\n  TRIVY_IMAGE: 'aquasec/trivy:0.76.2@sha256:abc'\n")
}

// fakeSources serves the three version APIs from tables filled by the test,
// records every request path, and counts the requests in flight.
type fakeSources struct {
	Server      *httptest.Server
	mu          sync.Mutex
	module      map[string]string // escaped module path -> latest version
	tag         map[string]string // owner/repo -> latest tag
	failPath    string            // request paths containing it answer 500
	log         []string          // request paths seen, in order
	inFlight    atomic.Int64
	maxInFlight atomic.Int64
}

// newFakeSources starts the fake server, closed again by the test cleanup.
func newFakeSources(t *testing.T) *fakeSources {
	t.Helper()
	f := &fakeSources{module: map[string]string{}, tag: map[string]string{}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.Server.Close)
	return f
}

// setDefaults fills the tables with versions matching the pins written by
// writePins, so a plain run reports every row as ok.
func (f *fakeSources) setDefaults() {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, m := range defaultTools() {
		f.module[escapePath(m.mod)] = "v1.0.0"
	}
	f.tag["opentofu/opentofu"] = "v1.11.0"
	f.tag["hashicorp/terraform-provider-google"] = "v7.5.0"
	f.tag["aquasecurity/trivy"] = "v0.76.2"
}

// setModule records the latest version served for one escaped module path.
func (f *fakeSources) setModule(key, version string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.module[key] = version
}

// setFail makes every request whose path contains s answer 500.
func (f *fakeSources) setFail(s string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failPath = s
}

// logged returns a copy of the request paths the server saw.
func (f *fakeSources) logged() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.log)
}

// enter counts one more request in flight and raises the observed maximum,
// so a test can check the client never exceeds maxConcurrent.
func (f *fakeSources) enter() {
	cur := f.inFlight.Add(1)
	for {
		m := f.maxInFlight.Load()
		if cur <= m || f.maxInFlight.CompareAndSwap(m, cur) {
			break
		}
	}
}

// leave counts one request less in flight.
func (f *fakeSources) leave() { f.inFlight.Add(-1) }

// handle answers the go releases, the module proxy and the GitHub releases
// API from the tables of the test. The sleep lets several requests overlap
// on the server so the concurrency limit can be observed.
func (f *fakeSources) handle(w http.ResponseWriter, r *http.Request) {
	f.enter()
	defer f.leave()
	f.mu.Lock()
	defer f.mu.Unlock()
	time.Sleep(10 * time.Millisecond)
	f.log = append(f.log, r.URL.Path)
	if f.failPath != "" && strings.Contains(r.URL.Path, f.failPath) {
		http.Error(w, "boom", http.StatusInternalServerError)
		return
	}
	switch {
	case strings.HasPrefix(r.URL.Path, "/dl/"):
		fmt.Fprint(w, `[{"version":"go1.99.0","stable":true}]`)
	case strings.HasSuffix(r.URL.Path, "/@latest"):
		key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/proxy/"), "/@latest")
		v, ok := f.module[key]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"version":%q}`, v)
	case strings.HasPrefix(r.URL.Path, "/gh/repos/"):
		repo := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/gh/repos/"), "/releases/latest")
		tag, ok := f.tag[repo]
		if !ok {
			http.NotFound(w, r)
			return
		}
		fmt.Fprintf(w, `{"tag_name":%q}`, tag)
	default:
		http.NotFound(w, r)
	}
}

// startRun prepares a temp dir with the five pins and a fake source server.
func startRun(t *testing.T) (string, *fakeSources) {
	t.Helper()
	dir := t.TempDir()
	writePins(t, dir)
	f := newFakeSources(t)
	f.setDefaults()
	return dir, f
}

// runOptions builds the options of run against dir and the fake sources.
func runOptions(dir string, f *fakeSources, out *strings.Builder) options {
	return options{
		Pins: pinPaths{
			GoMod:       filepath.Join(dir, "go.mod"),
			ToolsMod:    filepath.Join(dir, "tools", "go.mod"),
			TofuVersion: filepath.Join(dir, "infra", ".opentofu-version"),
			LockFile:    filepath.Join(dir, "infra", ".terraform.lock.hcl"),
			Taskfile:    filepath.Join(dir, "Taskfile.yml"),
		},
		Sources: sources{
			GoReleases: f.Server.URL + "/dl",
			Proxy:      f.Server.URL + "/proxy",
			GitHub:     f.Server.URL + "/gh",
		},
		Client: f.Server.Client(),
		Out:    out,
	}
}

// doRun calls run against dir and the fake sources, and returns the report.
func doRun(t *testing.T, dir string, f *fakeSources) (string, error) {
	t.Helper()
	var out strings.Builder
	err := run(context.Background(), runOptions(dir, f, &out))
	return out.String(), err
}

// cellGap splits the padded cells of a tabwriter line.
var cellGap = regexp.MustCompile(`\s{2,}`)

// rowsOf parses the report of run into one cell slice per row, after the
// header line. The tabwriter pads the cells, so runs of two spaces or more
// separate the cells.
func rowsOf(t *testing.T, out string) [][]string {
	t.Helper()
	lines := strings.Split(strings.TrimRight(out, "\n"), "\n")
	if len(lines) < 2 || !strings.HasPrefix(lines[0], "PIN") {
		t.Fatalf("report has no header:\n%s", out)
	}
	rows := make([][]string, 0, len(lines)-1)
	for _, l := range lines[1:] {
		rows = append(rows, cellGap.Split(strings.TrimSpace(l), -1))
	}
	return rows
}

// findRow returns the row with the given pin name.
func findRow(t *testing.T, rows [][]string, name string) []string {
	t.Helper()
	for _, r := range rows {
		if r[0] == name {
			return r
		}
	}
	t.Fatalf("no row named %s in %v", name, rows)
	return nil
}

// wantRow fails the test when the named row differs from want.
func wantRow(t *testing.T, rows [][]string, name string, want []string) {
	t.Helper()
	if got := findRow(t, rows, name); !reflect.DeepEqual(got, want) {
		t.Errorf("%s row = %v, want %v", name, got, want)
	}
}

func TestRunUpToDate(t *testing.T) {
	dir, f := startRun(t)
	out, err := doRun(t, dir, f)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	rows := rowsOf(t, out)
	if len(rows) != 6 {
		t.Fatalf("got %d rows, want 6:\n%s", len(rows), out)
	}
	wantRow(t, rows, "go", []string{"go", "1.99.0", "1.99.0", "go.dev/dl", "ok"})
	wantRow(t, rows, golangciMod, []string{golangciMod, "v1.0.0", "v1.0.0", "proxy.golang.org", "ok"})
	wantRow(t, rows, gofumptMod, []string{gofumptMod, "v1.0.0", "v1.0.0", "proxy.golang.org", "ok"})
	wantRow(t, rows, "opentofu", []string{"opentofu", "1.11.0", "1.11.0", "github.com/opentofu/opentofu", "ok"})
	wantRow(t, rows, "google provider", []string{"google provider", "7.5.0", "7.5.0", "github.com/hashicorp/terraform-provider-google", "ok"})
	wantRow(t, rows, "trivy", []string{"trivy", "0.76.2", "0.76.2", "github.com/aquasecurity/trivy", "ok"})
}

func TestRunSourceNewer(t *testing.T) {
	dir, f := startRun(t)
	writeFile(t, filepath.Join(dir, "tools", "go.mod"), toolsModContent([]toolLine{
		{golangciMod, "v1.0.0"},
		{gofumptMod, "v0.9.0"},
	}))
	out, err := doRun(t, dir, f)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	rows := rowsOf(t, out)
	wantRow(t, rows, gofumptMod, []string{gofumptMod, "v0.9.0", "v1.0.0", "proxy.golang.org", "outdated"})
	for _, r := range rows {
		if r[0] != gofumptMod && r[4] != "ok" {
			t.Errorf("row %s status %q, want ok", r[0], r[4])
		}
	}
}

func TestRunSourceError(t *testing.T) {
	dir, f := startRun(t)
	f.setFail("/gh/repos/aquasecurity/trivy")
	out, err := doRun(t, dir, f)
	if err == nil || !strings.Contains(err.Error(), "trivy") {
		t.Fatalf("error = %v, want one naming the trivy pin", err)
	}
	rows := rowsOf(t, out)
	if len(rows) != 6 {
		t.Fatalf("got %d rows, want 6:\n%s", len(rows), out)
	}
	wantRow(t, rows, "trivy", []string{"trivy", "0.76.2", "-", "github.com/aquasecurity/trivy", "unknown"})
	for _, r := range rows {
		if r[0] != "trivy" && r[4] != "ok" {
			t.Errorf("row %s status %q, want ok", r[0], r[4])
		}
	}
}

func TestRunEscapedModulePath(t *testing.T) {
	dir, f := startRun(t)
	writeFile(t, filepath.Join(dir, "tools", "go.mod"),
		toolsModContent([]toolLine{{"example.com/Azure/tool", "v1.0.0"}}))
	f.setModule("example.com/!azure/tool", "v1.0.0")
	out, err := doRun(t, dir, f)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	wantRow(t, rowsOf(t, out), "example.com/Azure/tool",
		[]string{"example.com/Azure/tool", "v1.0.0", "v1.0.0", "proxy.golang.org", "ok"})
	const want = "/proxy/example.com/!azure/tool/@latest"
	if !slices.Contains(f.logged(), want) {
		t.Errorf("server saw %v, want it to include %s", f.logged(), want)
	}
}

func TestRunMissingTofuPin(t *testing.T) {
	dir, f := startRun(t)
	if err := os.Remove(filepath.Join(dir, "infra", ".opentofu-version")); err != nil {
		t.Fatal(err)
	}
	out, err := doRun(t, dir, f)
	if err == nil || !strings.Contains(err.Error(), ".opentofu-version") {
		t.Fatalf("error = %v, want one naming the missing pin file", err)
	}
	rows := rowsOf(t, out)
	if len(rows) != 6 {
		t.Fatalf("got %d rows, want 6:\n%s", len(rows), out)
	}
	wantRow(t, rows, "opentofu", []string{"opentofu", "-", "1.11.0", "github.com/opentofu/opentofu", "unknown"})
	for _, r := range rows {
		if r[0] != "opentofu" && r[4] != "ok" {
			t.Errorf("row %s status %q, want ok", r[0], r[4])
		}
	}
}

func TestRunOrphanToolPackage(t *testing.T) {
	dir, f := startRun(t)
	tools := "module example.com/tools\n\ngo 1.25.0\n\nrequire (\n\tgithub.com/other/tool v1.0.0\n)\n\ntool (\n\texample.com/orphan/tool\n)\n"
	writeFile(t, filepath.Join(dir, "tools", "go.mod"), tools)
	out, err := doRun(t, dir, f)
	if err == nil || !strings.Contains(err.Error(), "no require line matches") {
		t.Fatalf("error = %v, want one about a missing require line", err)
	}
	rows := rowsOf(t, out)
	if len(rows) != 5 {
		t.Fatalf("got %d rows, want 5:\n%s", len(rows), out)
	}
	wantRow(t, rows, "example.com/orphan/tool",
		[]string{"example.com/orphan/tool", "-", "-", "proxy.golang.org", "unknown"})
	for _, p := range f.logged() {
		if strings.Contains(p, "orphan") {
			t.Errorf("a request was sent for the orphan package: %s", p)
		}
	}
}

func TestRunLimitsConcurrency(t *testing.T) {
	dir, f := startRun(t)
	mods := make([]toolLine, 0, 10)
	for i := range 10 {
		m := toolLine{fmt.Sprintf("example.com/tool%d", i), "v1.0.0"}
		mods = append(mods, m)
		f.setModule(m.mod, m.version)
	}
	writeFile(t, filepath.Join(dir, "tools", "go.mod"), toolsModContent(mods))
	out, err := doRun(t, dir, f)
	if err != nil {
		t.Fatalf("run: %v", err)
	}
	if rows := rowsOf(t, out); len(rows) != 14 {
		t.Errorf("got %d rows, want 14:\n%s", len(rows), out)
	}
	if peak := f.maxInFlight.Load(); peak > maxConcurrent {
		t.Errorf("server saw %d concurrent requests, limit is %d", peak, maxConcurrent)
	} else if peak < 2 {
		t.Errorf("requests did not overlap (peak %d), the limit is not exercised", peak)
	}
}

func TestRunSeesTheNextMajor(t *testing.T) {
	dir, f := startRun(t)
	f.setModule(escapePath(gofumptMod)+"/v2", "v2.0.1")
	f.setModule(escapePath(gofumptMod)+"/v3", "v3.4.0")
	out, err := doRun(t, dir, f)
	if err != nil {
		t.Fatal(err)
	}
	wantRow(t, rowsOf(t, out), gofumptMod, []string{gofumptMod, "v1.0.0", "v3.4.0", "proxy.golang.org", "outdated"})
}

func TestRunRefusesAnEmptyAnswer(t *testing.T) {
	dir, f := startRun(t)
	f.setModule(escapePath(gofumptMod), "")
	out, err := doRun(t, dir, f)
	if err == nil || !strings.Contains(err.Error(), gofumptMod) {
		t.Fatalf("error = %v, want one naming %s", err, gofumptMod)
	}
	wantRow(t, rowsOf(t, out), gofumptMod, []string{gofumptMod, "v1.0.0", "-", "proxy.golang.org", "unknown"})
}

func TestNextMajor(t *testing.T) {
	for in, want := range map[string]string{
		"example.com/a": "example.com/a/v2", "example.com/a/v2": "example.com/a/v3",
		"example.com/a/v10": "example.com/a/v11", "example.com/a/vuln": "example.com/a/vuln/v2",
	} {
		if got := nextMajor(in); got != want {
			t.Errorf("nextMajor(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestEscapePath(t *testing.T) {
	cases := []struct {
		in, want string
	}{
		{"example.com/tool", "example.com/tool"},
		{"example.com/Azure/tool", "example.com/!azure/tool"},
		{"Example", "!example"},
		{"AZ", "!a!z"},
	}
	for _, c := range cases {
		if got := escapePath(c.in); got != c.want {
			t.Errorf("escapePath(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}

func TestImageTag(t *testing.T) {
	cases := []struct {
		name, in, want string
		wantErr        bool
	}{
		{"plain", "aquasec/trivy:0.76.2", "0.76.2", false},
		{"with digest", "aquasec/trivy:0.76.2@sha256:abc", "0.76.2", false},
		{"no tag", "aquasec/trivy", "", true},
		{"empty tag", "aquasec/trivy:", "", true},
	}
	for _, c := range cases {
		got, err := imageTag(c.in)
		if (err != nil) != c.wantErr {
			t.Errorf("%s: imageTag(%q) error = %v, wantErr %v", c.name, c.in, err, c.wantErr)
		}
		if got != c.want {
			t.Errorf("%s: imageTag(%q) = %q, want %q", c.name, c.in, got, c.want)
		}
	}
}

func TestLongestModule(t *testing.T) {
	cases := []struct {
		name, pkg, want string
		requires        map[string]string
		ok              bool
	}{
		{"longest prefix wins", "example.com/a/b/c", "example.com/a/b", map[string]string{
			"example.com/a": "v1", "example.com/a/b": "v2",
		}, true},
		{"exact match beats prefix", "example.com/a/b", "example.com/a/b", map[string]string{
			"example.com/a": "v1", "example.com/a/b": "v2",
		}, true},
		{"boundary is respected", "example.com/ab", "", map[string]string{
			"example.com/a": "v1",
		}, false},
		{"no match", "example.com/x/y", "", map[string]string{
			"example.com/z": "v1",
		}, false},
	}
	for _, c := range cases {
		got, ok := longestModule(c.pkg, c.requires)
		if ok != c.ok || got != c.want {
			t.Errorf("%s: longestModule(%q) = %q, %v, want %q, %v", c.name, c.pkg, got, ok, c.want, c.ok)
		}
	}
}
