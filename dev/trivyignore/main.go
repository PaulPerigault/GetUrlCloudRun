// Command trivyignore checks the exceptions of a .trivyignore file: each entry
// needs a valid id, a live expiry date, and a comment right above it with an
// https link and text.
//
//	go run ./dev/trivyignore -file .trivyignore
package main

import (
	"bufio"
	"flag"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

const (
	maxDaysAhead = 90 // furthest expiry accepted, in days after today
	dateLayout   = "2006-01-02"
)

var idRe = regexp.MustCompile(`^(CVE-\d{4}-\d{4,}|GHSA(-[0-9a-z]{4}){3})$`)

type checker struct {
	today  time.Time
	seen   map[string]bool
	reason []string
	no     int
	out    []string
}

// check returns one message per problem with the exceptions in r, in file order.
func check(r io.Reader, today time.Time) []string {
	c := &checker{today: today, seen: map[string]bool{}}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		c.no++
		text := strings.TrimSpace(sc.Text())
		switch {
		case text == "":
			c.reason = nil
		case strings.HasPrefix(text, "#"):
			c.reason = append(c.reason, text)
		default:
			c.entry(text)
		}
	}
	if err := sc.Err(); err != nil {
		c.fail("cannot read: %v", err)
	}
	return c.out
}

func (c *checker) entry(text string) {
	id, exp, problem := parseEntry(text)
	if problem != "" {
		c.fail("%s", problem)
	} else {
		c.expiry(exp)
	}
	c.justification()
	if id != "" {
		if c.seen[id] {
			c.fail("duplicate id %s", id)
		}
		c.seen[id] = true
	}
	c.reason = nil
}

func parseEntry(text string) (id string, exp time.Time, problem string) {
	problem = fmt.Sprintf("entry %q wants ID exp:YYYY-MM-DD", text)
	f := strings.Fields(text)
	if len(f) != 2 || !strings.HasPrefix(f[1], "exp:") || !idRe.MatchString(f[0]) {
		return "", exp, problem
	}
	exp, err := time.Parse(dateLayout, strings.TrimPrefix(f[1], "exp:"))
	if err != nil {
		return f[0], time.Time{}, problem
	}
	return f[0], exp, ""
}

func (c *checker) expiry(exp time.Time) {
	y, m, d := c.today.Date()
	today := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	if exp.Before(today) {
		c.fail("expiry %s is before today", exp.Format(dateLayout))
	} else if exp.After(today.AddDate(0, 0, maxDaysAhead)) {
		c.fail("expiry %s is more than %d days after today", exp.Format(dateLayout), maxDaysAhead)
	}
}

func (c *checker) justification() {
	if len(c.reason) == 0 {
		c.fail("no reason: comment lines sit directly above the entry")
		return
	}
	var words []string
	var link bool
	for _, line := range c.reason {
		for _, tok := range strings.Fields(strings.TrimPrefix(line, "#")) {
			if strings.Contains(tok, "https://") {
				link = true
			} else {
				words = append(words, tok)
			}
		}
	}
	if !link {
		c.fail("reason has no https:// link")
	} else if len(words) == 0 {
		c.fail("reason has no text besides the https:// link")
	}
}

func (c *checker) fail(format string, args ...any) {
	c.out = append(c.out, fmt.Sprintf("line %d: %s", c.no, fmt.Sprintf(format, args...)))
}

func main() {
	file := flag.String("file", ".trivyignore", "file with the Trivy exceptions")
	flag.Parse()
	data, err := os.ReadFile(*file)
	if err != nil {
		fmt.Fprintln(os.Stderr, "trivyignore:", err)
		os.Exit(1)
	}
	problems := check(strings.NewReader(string(data)), time.Now())
	if len(problems) > 0 {
		for _, p := range problems {
			fmt.Fprintln(os.Stderr, p)
		}
		os.Exit(1)
	}
	fmt.Printf("trivyignore: %d exception(s), all justified and current\n", count(data))
}

func count(data []byte) int {
	n := 0
	for _, line := range strings.Split(string(data), "\n") {
		if t := strings.TrimSpace(line); t != "" && !strings.HasPrefix(t, "#") {
			n++
		}
	}
	return n
}
