package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync"
)

var (
	errNotFound  = errors.New("not found")
	errNoVersion = errors.New("the source answered without a version")
)

const (
	userAgent = "getcloudrun-outdated"
	maxBody   = 5 << 20
)

// sources are the base URLs asked for the latest versions, injected as
// struct fields with the real defaults set in main so a test can point them
// at an httptest server.
type sources struct {
	GoReleases string // go.dev/dl
	Proxy      string // proxy.golang.org, the Go module proxy
	GitHub     string // api.github.com, the releases API
}

// latest asks the source of p for the latest published version, without a
// leading v. An error from this function does not name the pin yet.
func (s sources) latest(ctx context.Context, c *http.Client, p pin) (string, error) {
	switch p.Kind {
	case kindGo:
		var rs []struct {
			Version string
			Stable  bool
		}
		if err := getJSON(ctx, c, s.GoReleases+"/?mode=json", &rs); err != nil {
			return "", err
		}
		for _, r := range rs {
			if r.Stable {
				return strings.TrimPrefix(r.Version, "go"), nil
			}
		}
		return "", fmt.Errorf("no stable release listed")
	case kindModule:
		return s.latestModule(ctx, c, p.Target)
	case kindGitHub:
		var r struct {
			Tag string `json:"tag_name"`
		}
		if err := getJSON(ctx, c, s.GitHub+"/repos/"+p.Target+"/releases/latest", &r); err != nil {
			return "", err
		}
		if r.Tag == "" {
			return "", errNoVersion
		}
		return strings.TrimPrefix(r.Tag, "v"), nil
	default:
		return "", fmt.Errorf("unknown pin kind %q", p.Kind)
	}
}

// latestModule asks the module proxy, then follows the major versions: v2 and
// later live at another module path, which @latest of the pinned path ignores.
func (s sources) latestModule(ctx context.Context, c *http.Client, mod string) (string, error) {
	latest := ""
	for {
		var v struct {
			Version string
		}
		err := getJSON(ctx, c, s.Proxy+"/"+escapePath(mod)+"/@latest", &v)
		if latest != "" && errors.Is(err, errNotFound) {
			return latest, nil
		}
		if err != nil {
			return "", err
		}
		if v.Version == "" {
			return "", errNoVersion
		}
		latest, mod = v.Version, nextMajor(mod)
	}
}

// nextMajor is the module path of the next major version: a becomes a/v2,
// a/v2 becomes a/v3.
func nextMajor(mod string) string {
	if i := strings.LastIndex(mod, "/v"); i >= 0 {
		if n, err := strconv.Atoi(mod[i+2:]); err == nil && n >= 2 {
			return fmt.Sprintf("%s/v%d", mod[:i], n+1)
		}
	}
	return mod + "/v2"
}

// getJSON decodes the JSON body of a GET. The body is bounded, and a
// non-200 status is an error naming the URL.
func getJSON(ctx context.Context, c *http.Client, url string, v any) error {
	if c == nil {
		c = http.DefaultClient
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, http.NoBody)
	if err != nil {
		return err
	}
	req.Header.Set("User-Agent", userAgent)
	resp, err := c.Do(req)
	if err != nil {
		return fmt.Errorf("get %s: %w", url, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusGone {
		return fmt.Errorf("%w: status %d from %s", errNotFound, resp.StatusCode, url)
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("status %d from %s", resp.StatusCode, url)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxBody+1))
	if err != nil {
		return fmt.Errorf("read %s: %w", url, err)
	}
	if len(data) > maxBody {
		return fmt.Errorf("%s: body larger than %d bytes", url, maxBody)
	}
	if err := json.Unmarshal(data, v); err != nil {
		return fmt.Errorf("decode %s: %w", url, err)
	}
	return nil
}

// escapePath lower cases the upper case letters of a module path with the !
// prefix the Go module proxy requires (Azure becomes !azure).
func escapePath(mod string) string {
	var b strings.Builder
	for i := 0; i < len(mod); i++ {
		c := mod[i]
		if c >= 'A' && c <= 'Z' {
			b.WriteByte('!')
			c += 'a' - 'A'
		}
		b.WriteByte(c)
	}
	return b.String()
}

// fetchResult is the answer for one pin: an empty latest and err set when
// the source could not be reached or answered.
type fetchResult struct {
	latest string
	err    error
}

// fetchAll asks every source, at most maxConcurrent requests at a time, and
// keeps the answers aligned with pins so the printed order is stable. Each
// error names the pin.
func fetchAll(ctx context.Context, s sources, c *http.Client, pins []pin) ([]string, error) {
	res := make([]fetchResult, len(pins))
	sem := make(chan struct{}, maxConcurrent)
	var wg sync.WaitGroup
	for i, p := range pins {
		if p.Kind != kindGo && p.Target == "" {
			continue // no module matched the tool package, nothing to ask
		}
		wg.Add(1)
		go func(i int, p pin) {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			v, err := s.latest(ctx, c, p)
			if err != nil {
				err = fmt.Errorf("%s: %w", p.Name, err)
			}
			res[i] = fetchResult{latest: v, err: err}
		}(i, p)
	}
	wg.Wait()
	var errs []error
	latest := make([]string, len(pins))
	for i, r := range res {
		latest[i] = r.latest
		if r.err != nil {
			errs = append(errs, r.err)
		}
	}
	return latest, errors.Join(errs...)
}
