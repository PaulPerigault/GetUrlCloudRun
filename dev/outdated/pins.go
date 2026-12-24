package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
)

// The three kinds of sources a pin can be checked against.
const (
	kindGo     = "go"
	kindModule = "module"
	kindGitHub = "github"
)

// googleProvider is the OpenTofu address of the provider pinned in the lock file.
const googleProvider = "registry.opentofu.org/hashicorp/google"

// pinPaths are the files the pins are read from, relative to the repository
// root and injected so a test can use t.TempDir().
type pinPaths struct {
	GoMod       string
	ToolsMod    string
	TofuVersion string
	LockFile    string
	Taskfile    string
}

// pin is one row of the report: the label, what to ask for the latest
// version, and the result of reading the pin (current, or err).
type pin struct {
	Name    string // label of the PIN column
	Kind    string // kindGo, kindModule or kindGitHub
	Target  string // module path (module) or owner/repo (github)
	Source  string // label of the SOURCE column
	current string // pinned version, empty when the pin could not be read
	err     error  // why the pin could not be read
}

// readPins reads every pin, in the order the rows are printed. A pin that
// cannot be read keeps its place with an empty current version, and its
// error is joined into the returned error.
func readPins(pp pinPaths) ([]pin, error) {
	var pins []pin
	var errs []error
	add := func(p pin, current string, err error) {
		p.current = current
		p.err = err
		pins = append(pins, p)
		if err != nil {
			errs = append(errs, err)
		}
	}
	v, err := goVersion(pp.GoMod)
	add(pin{Name: "go", Kind: kindGo, Source: "go.dev/dl"}, v, err)

	tpins, terr := toolPins(pp.ToolsMod)
	pins = append(pins, tpins...)
	if terr != nil {
		errs = append(errs, terr)
	}

	v, err = readPlainVersion(pp.TofuVersion)
	add(pin{
		Name: "opentofu", Kind: kindGitHub,
		Target: "opentofu/opentofu", Source: "github.com/opentofu/opentofu",
	}, v, err)

	v, err = providerVersion(pp.LockFile, googleProvider)
	add(pin{
		Name: "google provider", Kind: kindGitHub,
		Target: "hashicorp/terraform-provider-google",
		Source: "github.com/hashicorp/terraform-provider-google",
	}, v, err)

	v, err = trivyTag(pp.Taskfile)
	add(pin{
		Name: "trivy", Kind: kindGitHub,
		Target: "aquasecurity/trivy", Source: "github.com/aquasecurity/trivy",
	}, v, err)

	return pins, errors.Join(errs...)
}

// toolPins maps every tool package of tools/go.mod to its module by the
// longest matching require line and takes the module version as the pin.
func toolPins(path string) ([]pin, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read pinned tools: %w", err)
	}
	pkgs, requires := parseMod(string(data))
	var pins []pin
	var errs []error
	for _, pkg := range pkgs {
		p := pin{Name: pkg, Kind: kindModule, Source: "proxy.golang.org"}
		if mod, ok := longestModule(pkg, requires); ok {
			p.Target, p.current = mod, requires[mod]
		} else {
			p.err = fmt.Errorf("%s: no require line matches the tool package %s", path, pkg)
			errs = append(errs, p.err)
		}
		pins = append(pins, p)
	}
	if len(pkgs) == 0 {
		errs = append(errs, fmt.Errorf("%s: no tool packages found", path))
	}
	return pins, errors.Join(errs...)
}

// parseMod returns the tool packages and the require versions of a go.mod file.
func parseMod(src string) ([]string, map[string]string) {
	requires := map[string]string{}
	for _, l := range blockLines(src, "require") {
		if f := strings.Fields(l); len(f) >= 2 {
			requires[f[0]] = f[1]
		}
	}
	var pkgs []string
	for _, l := range blockLines(src, "tool") {
		if f := strings.Fields(l); len(f) == 1 {
			pkgs = append(pkgs, f[0])
		}
	}
	return pkgs, requires
}

// blockLines yields the lines of each `name (` ... `)` block of a go.mod
// file, and the argument of each single-line `name argument`.
func blockLines(src, name string) []string {
	var out []string
	inBlock := false
	for _, line := range strings.Split(src, "\n") {
		t := strings.TrimSpace(line)
		switch {
		case t == "" || strings.HasPrefix(t, "//"):
		case inBlock && t == ")":
			inBlock = false
		case inBlock:
			out = append(out, t)
		case t == name+" (":
			inBlock = true
		case strings.HasPrefix(t, name+" "):
			out = append(out, strings.TrimPrefix(t, name+" "))
		}
	}
	return out
}

// longestModule returns the longest require line that is a module path
// containing pkg.
func longestModule(pkg string, requires map[string]string) (string, bool) {
	best := ""
	for mod := range requires {
		if (pkg == mod || strings.HasPrefix(pkg, mod+"/")) && len(mod) > len(best) {
			best = mod
		}
	}
	return best, best != ""
}

// goVersion takes the toolchain line of go.mod when present, else the go
// line, without the leading go of the version.
func goVersion(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read pinned go: %w", err)
	}
	goLine, toolchain := "", ""
	for _, line := range strings.Split(string(data), "\n") {
		f := strings.Fields(line)
		if len(f) != 2 {
			continue
		}
		switch f[0] {
		case "go":
			goLine = f[1]
		case "toolchain":
			toolchain = f[1]
		}
	}
	v := toolchain
	if v == "" {
		v = goLine
	}
	if v == "" {
		return "", fmt.Errorf("%s: no go or toolchain line", path)
	}
	return strings.TrimPrefix(v, "go"), nil
}

// readPlainVersion reads a file holding a single version, like
// infra/.opentofu-version.
func readPlainVersion(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read pinned version: %w", err)
	}
	v := strings.TrimSpace(string(data))
	if v == "" || strings.ContainsAny(v, " /\\\n") {
		return "", fmt.Errorf("%s: %q is not a version", path, v)
	}
	return v, nil
}

// providerVersion reads the version of one provider block of a lock file.
func providerVersion(path, address string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read pinned provider: %w", err)
	}
	inBlock := false
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if !inBlock {
			inBlock = t == fmt.Sprintf("provider %q {", address)
			continue
		}
		if t == "}" {
			inBlock = false
			continue
		}
		if v, ok := versionLine(t); ok {
			return v, nil
		}
	}
	return "", fmt.Errorf("%s: no version for provider %q", path, address)
}

// versionLine returns the value of a `version = "x"` lock file line.
func versionLine(line string) (string, bool) {
	f := strings.Fields(line)
	if !strings.HasPrefix(line, "version") || len(f) != 3 || f[1] != "=" {
		return "", false
	}
	return strings.Trim(f[2], `"`), true
}

// trivyTag reads the tag of the TRIVY_IMAGE variable of Taskfile.yml.
func trivyTag(path string) (string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("read pinned image: %w", err)
	}
	for _, line := range strings.Split(string(data), "\n") {
		t := strings.TrimSpace(line)
		if !strings.HasPrefix(t, "TRIVY_IMAGE:") {
			continue
		}
		img := strings.Trim(strings.TrimSpace(strings.TrimPrefix(t, "TRIVY_IMAGE:")), `"'`)
		return imageTag(img)
	}
	return "", fmt.Errorf("%s: no TRIVY_IMAGE variable", path)
}

// imageTag is the tag of aquasec/trivy:0.76.2@sha256:... (the digest is optional).
func imageTag(img string) (string, error) {
	if i := strings.IndexByte(img, '@'); i >= 0 {
		img = img[:i]
	}
	i := strings.LastIndexByte(img, ':')
	if i < 0 || i == len(img)-1 {
		return "", fmt.Errorf("%q has no tag", img)
	}
	return img[i+1:], nil
}
