// Package automerge tests the script of the dependabot-automerge workflow.
package automerge

import (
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

// TestOnlyMinorAndPatchAreMerged runs the real script with a fake gh. The cases
// are real pull requests with the type that fetch-metadata gives them.
func TestOnlyMinorAndPatchAreMerged(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the workflow runs on Linux")
	}
	bin := t.TempDir()
	fake := "#!/bin/sh\necho \"MERGE $*\"\n"
	if err := os.WriteFile(filepath.Join(bin, "gh"), []byte(fake), 0o700); err != nil { //nolint:gosec // an executable stub
		t.Fatal(err)
	}
	const semver = "version-update:semver-"
	tests := []struct {
		title, branch, update string
		merged                bool
	}{
		{"bump actions/setup-go from 7.0.0 to 7.1.0", "dependabot/github_actions/actions/setup-go-7.1.0", semver + "minor", true},
		{"bump the dev-tools group in /tools with 3 updates", "dependabot/go_modules/tools/dev-tools-38b8b00946", semver + "patch", true},
		{"bump node from 24-alpine to 26-alpine", "dependabot/docker/node-26-alpine", semver + "major", false},
		{"bump actions/checkout from 4 to 7", "dependabot/github_actions/actions/checkout-7", semver + "major", false},
		{"bump postgres from 13.18 to 18.6", "dependabot/docker_compose/postgres-18.6", semver + "major", false},
		{"bump golang from `0a5f7fe` to `70bd7dd`", "dependabot/docker/golang-70bd7dd", "", false},
		{"bump hashicorp/google from 8.11.0 to 8.12.0 in /infra", "dependabot/terraform/infra/hashicorp/google-8.12.0", semver + "minor", false},
		{"bump cloudflare/cloudflare from 5.29.0 to 5.30.0", "dependabot/opentofu/infra/cloudflare/cloudflare-5.30.0", semver + "minor", false},
	}
	body := script(t)
	for _, tc := range tests {
		t.Run(tc.title, func(t *testing.T) {
			cmd := exec.Command("sh", "-e", "-c", body)
			cmd.Env = []string{"PATH=" + bin, "PR_URL=https://example.test/pull/1", "BRANCH=" + tc.branch, "UPDATE_TYPE=" + tc.update}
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
