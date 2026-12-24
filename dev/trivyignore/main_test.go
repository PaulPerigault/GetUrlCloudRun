package main

import (
	"strings"
	"testing"
	"time"
)

const (
	reason = "# Safe for us, triage at https://ex.dev/a\n"
	entry  = "CVE-2026-12345 exp:2026-12-31\n"

	noReason = "no reason: the line just above must be: # why it is accepted: https://link"
)

func TestCheck(t *testing.T) {
	day := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)
	tests := []struct{ a, in, want string }{
		{"empty file", "", ""},
		{"header comment only", "# Keep exceptions short lived\n", ""},
		{"one valid entry", reason + entry, ""},
		{"two valid entries", reason + entry + "\n" + reason + "GHSA-aaaa-bbbb-cccc exp:2026-12-25\n", ""},
		{"entry without a date", reason + "CVE-2026-12345\n", `line 2: entry "CVE-2026-12345" wants ID exp:YYYY-MM-DD`},
		{"expiry not a real date", reason + "CVE-2026-12345 exp:2026-02-30\n", `line 2: entry "CVE-2026-12345 exp:2026-02-30" wants ID exp:YYYY-MM-DD`},
		{"expiry before today", reason + "CVE-2026-12345 exp:2026-12-23\n", "line 2: expiry 2026-12-23 has passed"},
		{"expiry today", reason + "CVE-2026-12345 exp:2026-12-24\n", "line 2: expiry 2026-12-24 has passed"},
		{"expiry tomorrow", reason + "CVE-2026-12345 exp:2026-12-25\n", ""},
		{"expiry in exactly 90 days", reason + "CVE-2026-12345 exp:2027-03-24\n", ""},
		{"expiry in 91 days", reason + "CVE-2026-12345 exp:2027-03-25\n", "line 2: expiry 2027-03-25 is more than 90 days after today"},
		{"reason without a link", "# Checked by hand\n" + entry, "line 2: " + noReason},
		{"reason with only a link", "# https://ex.dev/a\n" + entry, "line 2: " + noReason},
		{"heading above a bare link", "# Entries:\n# https://ex.dev/a\n" + entry, "line 3: " + noReason},
		{"blank line under the reason", reason + "\n" + entry, "line 3: " + noReason},
		{"same id twice", reason + entry + reason + entry, "line 4: duplicate id CVE-2026-12345"},
		{"windows line ends", strings.ReplaceAll(reason+entry, "\n", "\r\n"), ""},
	}
	for _, tt := range tests {
		t.Run(tt.a, func(t *testing.T) {
			got := check(strings.NewReader(tt.in), day)
			if strings.Join(got, " | ") != tt.want {
				t.Fatalf("got %q want %q", got, tt.want)
			}
		})
	}
}
