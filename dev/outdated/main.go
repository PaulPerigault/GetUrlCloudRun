// Command outdated prints every tool pinned in this repository with its
// current and its latest published version.
//
//	go run ./dev/outdated [-root DIR]
//
// It reads the pins of go.mod, tools/go.mod, infra/.opentofu-version,
// infra/.terraform.lock.hcl and Taskfile.yml, and asks go.dev, the Go module
// proxy and the GitHub releases API. It is read only, it takes no credential
// and it exits 0 even when everything is old: it exits 1 only when a pin
// cannot be read or a source cannot be reached, after printing the rows it has.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"
)

const (
	timeout       = 30 * time.Second
	maxConcurrent = 4
)

type options struct {
	Pins    pinPaths
	Sources sources
	Client  *http.Client // nil means http.DefaultClient
	Out     io.Writer
}

func main() {
	root := flag.String("root", ".", "repository root the pins are read from")
	flag.Parse()
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	err := run(ctx, options{
		Pins: pinPaths{
			GoMod:       filepath.Join(*root, "go.mod"),
			ToolsMod:    filepath.Join(*root, "tools", "go.mod"),
			TofuVersion: filepath.Join(*root, "infra", ".opentofu-version"),
			LockFile:    filepath.Join(*root, "infra", ".terraform.lock.hcl"),
			Taskfile:    filepath.Join(*root, "Taskfile.yml"),
		},
		Sources: sources{
			GoReleases: "https://go.dev/dl",
			Proxy:      "https://proxy.golang.org",
			GitHub:     "https://api.github.com",
		},
		Client: &http.Client{},
		Out:    os.Stdout,
	})
	if err != nil {
		fmt.Fprintln(os.Stderr, "outdated:", err)
		os.Exit(1)
	}
}

// run prints every row it can, then returns the pin and source failures.
func run(ctx context.Context, o options) error {
	pins, perr := readPins(o.Pins)
	latest, ferr := fetchAll(ctx, o.Sources, o.Client, pins)
	derr := printRows(o.Out, pins, latest)
	return errors.Join(perr, ferr, derr)
}

func printRows(out io.Writer, pins []pin, latest []string) error {
	w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
	if _, err := fmt.Fprintln(w, "PIN\tCURRENT\tLATEST\tSOURCE\tSTATUS"); err != nil {
		return err
	}
	for i, p := range pins {
		cur, lat := dash(p.current), dash(latest[i])
		st := rowStatus(p, latest[i])
		if _, err := fmt.Fprintf(w, "%s\t%s\t%s\t%s\t%s\n", p.Name, cur, lat, p.Source, st); err != nil {
			return err
		}
	}
	return w.Flush()
}

func dash(s string) string {
	if s == "" {
		return "-"
	}
	return s
}

// rowStatus compares after removing a leading v: equal is ok, different is
// outdated, and a pin or a source that failed is unknown. No semver parsing.
func rowStatus(p pin, latest string) string {
	if p.err != nil || p.current == "" || latest == "" {
		return "unknown"
	}
	if strings.TrimPrefix(p.current, "v") == strings.TrimPrefix(latest, "v") {
		return "ok"
	}
	return "outdated"
}
