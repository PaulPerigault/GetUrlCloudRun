// Package automerge tests the script of the dependabot-automerge workflow.
package automerge

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

const workflow = "../../.github/workflows/dependabot-automerge.yml"

// script returns the last run block of the workflow, without its indentation.
func script(t *testing.T) string {
	t.Helper()
	raw, err := os.ReadFile(workflow)
	if err != nil {
		t.Fatal(err)
	}
	_, block, ok := strings.Cut(strings.ReplaceAll(string(raw), "\r\n", "\n"), "        run: |\n")
	if !ok || strings.Contains(block, "run: |") {
		t.Fatal("the workflow must hold exactly one run block")
	}
	return strings.ReplaceAll(block, "\n          ", "\n")
}

// The update types that fetch-metadata gives.
const (
	patch = "version-update:semver-patch"
	minor = "version-update:semver-minor"
	major = "version-update:semver-major"
)

// updates builds the updated-dependencies-json output from triples of update
// type, previous version and new version.
func updates(fields ...string) string {
	var items []string
	for i := 0; i+2 < len(fields); i += 3 {
		items = append(items, fmt.Sprintf(`{"dependencyName":"d%d","updateType":%q,"prevVersion":%q,"newVersion":%q}`, i, fields[i], fields[i+1], fields[i+2]))
	}
	return "[" + strings.Join(items, ",") + "]"
}

// TestOnlyMinorAndPatchAreMerged runs the real script with a fake gh, on real
// pull requests and on made-up edge cases.
func TestOnlyMinorAndPatchAreMerged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the workflow runs on Linux")
	}
	if _, err := exec.LookPath("jq"); err != nil {
		t.Fatal("jq is needed, it is on the GitHub runners: ", err)
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\necho \"MERGE $*\"\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o700); err != nil { //nolint:gosec // an executable stub
		t.Fatal(err)
	}
	tests := []struct {
		title, branch, updates string
		merged                 bool
	}{
		{"bump actions/setup-go from 7.0.0 to 7.1.0", "dependabot/github_actions/actions/setup-go-7.1.0", updates(minor, "7.0.0", "7.1.0"), true},
		{"bump the dev-tools group in /tools with 2 updates", "dependabot/go_modules/tools/dev-tools-38b8b00946", updates(patch, "v1.2.3", "v1.2.4", minor, "2.1.0", "2.2.0"), true},
		{"bump num-traits from 0.2.18 to 0.2.19", "dependabot/cargo/num-traits-0.2.19", updates(patch, "0.2.18", "0.2.19"), true},
		{"bump num-bigint from 0.4.8 to 0.5.1", "dependabot/cargo/num-bigint-0.5.1", updates(minor, "0.4.8", "0.5.1"), false},
		{"bump golang.org/x/net from v0.30.0 to v0.31.0", "dependabot/go_modules/golang.org/x/net-0.31.0", updates(minor, "v0.30.0", "v0.31.0"), false},
		{"bump a from 0.0.3 to 0.0.4", "dependabot/npm_and_yarn/a-0.0.4", updates(patch, "0.0.3", "0.0.4"), false},
		{"a 0.x minor without the previous version", "dependabot/cargo/a-0.5.0", updates(minor, "", "0.5.0"), false},
		{"a minor without the previous version", "dependabot/cargo/a-1.3.0", updates(minor, "", "1.3.0"), true},
		{"an update without versions", "dependabot/cargo/a", updates(minor, "", ""), false},
		{"a group that holds a 0.x minor", "dependabot/cargo/rust-1234", updates(patch, "1.0.1", "1.0.2", minor, "0.4.8", "0.5.1"), false},
		{"a group that holds a major", "dependabot/cargo/rust-5678", updates(patch, "1.0.1", "1.0.2", major, "1.0.0", "2.0.0"), false},
		{"bump node from 24-alpine to 26-alpine", "dependabot/docker/node-26-alpine", updates(major, "24-alpine", "26-alpine"), false},
		{"bump actions/checkout from 4 to 7", "dependabot/github_actions/actions/checkout-7", updates(major, "4", "7"), false},
		{"bump golang from `0a5f7fe` to `70bd7dd`", "dependabot/docker/golang-70bd7dd", updates("", "0a5f7fe", "70bd7dd"), false},
		{"bump hashicorp/google from 8.11.0 to 8.12.0 in /infra", "dependabot/terraform/infra/hashicorp/google-8.12.0", updates(minor, "8.11.0", "8.12.0"), false},
		{"bump cloudflare/cloudflare from 5.29.0 to 5.30.0", "dependabot/opentofu/infra/cloudflare/cloudflare-5.30.0", updates(minor, "5.29.0", "5.30.0"), false},
		{"bump a and b", "dependabot/npm_and_yarn/multi-3fc1061ce6", updates(patch, "1.0.1", "1.0.2", "", "", ""), false},
		{"no update", "dependabot/cargo/empty", "[]", false},
		{"no metadata", "dependabot/cargo/none", "", false},
		{"unreadable metadata", "dependabot/cargo/bad", "{", false},
	}
	body := script(t)
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			cmd := exec.Command("sh", "-e", "-c", body)
			cmd.Env = []string{"PATH=" + bin + ":" + os.Getenv("PATH"), "PR_URL=https://example.test/pull/1", "BRANCH=" + tc.branch, "UPDATES=" + tc.updates}
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, out)
			}
			if got := strings.Contains(string(out), "MERGE pr merge --auto --squash"); got != tc.merged {
				t.Fatalf("merged=%v, want %v: %s", got, tc.merged, out)
			}
		})
	}
}
