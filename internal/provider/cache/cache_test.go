package cache_test

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider"
	"github.com/PaulPerigault/GetUrlCloudRun/internal/provider/cache"
)

const (
	ttl = 10 * time.Second
	// limit is the number of pages the cache keeps.
	limit = 64
)

var errUpstream = errors.New("upstream failed")

// counter is a provider that counts its calls. When gate is set, a list call
// waits for the gate or for the end of its context.
type counter struct {
	lists, gets atomic.Int64
	fail        atomic.Bool
	gate        chan struct{}
}

func (p *counter) Name() string { return "counter" }

func (p *counter) GetService(context.Context, string) (provider.Service, error) {
	p.gets.Add(1)
	return provider.Service{Name: "api"}, nil
}

func (p *counter) ListServices(ctx context.Context, page provider.Page) ([]provider.Service, string, error) {
	p.lists.Add(1)
	if p.gate != nil {
		select {
		case <-p.gate:
		case <-ctx.Done():
			return nil, "", ctx.Err()
		}
	}
	if p.fail.Load() {
		return nil, "", errUpstream
	}
	return []provider.Service{{Name: "api" + page.Token}}, "next" + page.Token, nil
}

type clock struct{ t time.Time }

func (c *clock) now() time.Time { return c.t }

func setup() (*counter, *clock, *cache.Cache) {
	p, c := &counter{}, &clock{t: time.Unix(1_000, 0)}
	return p, c, cache.New(p, ttl, c.now)
}

func list(t *testing.T, c *cache.Cache, page provider.Page) []provider.Service {
	t.Helper()
	services, next, err := c.ListServices(t.Context(), page)
	if err != nil {
		t.Fatal(err)
	}
	if len(services) != 1 || services[0].Name != "api"+page.Token || next != "next"+page.Token {
		t.Fatalf("page %+v answered %v, %q", page, services, next)
	}
	return services
}

func wantLists(t *testing.T, p *counter, want int64) {
	t.Helper()
	if got := p.lists.Load(); got != want {
		t.Fatalf("%d calls reached the provider, want %d", got, want)
	}
}

func TestPageIsKeptUntilTheTTL(t *testing.T) {
	p, clk, c := setup()
	list(t, c, provider.Page{})
	clk.t = clk.t.Add(ttl - 1)
	list(t, c, provider.Page{})
	wantLists(t, p, 1)
	clk.t = clk.t.Add(1)
	list(t, c, provider.Page{})
	wantLists(t, p, 2)
}

func TestPagesAreKeptApart(t *testing.T) {
	p, _, c := setup()
	pages := []provider.Page{{}, {Size: 5}, {Size: 5, Token: "a"}}
	for range 2 {
		for _, page := range pages {
			list(t, c, page)
		}
	}
	wantLists(t, p, int64(len(pages)))
}

func TestErrorIsNotKept(t *testing.T) {
	p, clk, c := setup()
	p.fail.Store(true)
	if _, _, err := c.ListServices(t.Context(), provider.Page{}); !errors.Is(err, errUpstream) {
		t.Fatalf("err = %v", err)
	}
	p.fail.Store(false)
	list(t, c, provider.Page{})
	wantLists(t, p, 2)

	clk.t = clk.t.Add(ttl)
	p.fail.Store(true)
	if _, _, err := c.ListServices(t.Context(), provider.Page{}); !errors.Is(err, errUpstream) {
		t.Fatalf("an expired page hid the error: %v", err)
	}
}

func TestAnswerIsACopy(t *testing.T) {
	_, _, c := setup()
	for range 3 {
		list(t, c, provider.Page{})[0].Name = "changed"
	}
}

func TestGetServiceAndNameAreNotCached(t *testing.T) {
	p, _, c := setup()
	for range 2 {
		if _, err := c.GetService(t.Context(), "api"); err != nil {
			t.Fatal(err)
		}
	}
	if p.gets.Load() != 2 || c.Name() != "counter" {
		t.Fatalf("gets = %d, name = %q", p.gets.Load(), c.Name())
	}
}

// ask lists the page in the background and returns the channel of its error.
func ask(ctx context.Context, c *cache.Cache, page provider.Page) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, _, err := c.ListServices(ctx, page)
		done <- err
	}()
	return done
}

func TestConcurrentCallsAskOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, c := setup()
		p.gate = make(chan struct{})
		calls := make([]<-chan error, 50)
		for i := range calls {
			calls[i] = ask(t.Context(), c, provider.Page{})
		}
		synctest.Wait()
		wantLists(t, p, 1)
		close(p.gate)
		for _, call := range calls {
			if err := <-call; err != nil {
				t.Error(err)
			}
		}
		wantLists(t, p, 1)
	})
}

func TestPagesDoNotWaitForEachOther(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, c := setup()
		p.gate = make(chan struct{})
		first, other := ask(t.Context(), c, provider.Page{}), ask(t.Context(), c, provider.Page{Token: "a"})
		synctest.Wait()
		wantLists(t, p, 2)
		close(p.gate)
		if err := errors.Join(<-first, <-other); err != nil {
			t.Fatal(err)
		}
	})
}

// TestCancelledCallerLeavesAlone cancels the caller that asks the provider, then
// one that waits: the last one must still get its answer.
func TestCancelledCallerLeavesAlone(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, c := setup()
		p.gate = make(chan struct{})
		var calls [2]<-chan error
		var cancels [2]context.CancelFunc
		for i := range calls {
			var ctx context.Context
			ctx, cancels[i] = context.WithCancel(t.Context())
			calls[i] = ask(ctx, c, provider.Page{})
			synctest.Wait()
		}
		last := ask(t.Context(), c, provider.Page{})
		synctest.Wait()
		for _, i := range []int{1, 0} {
			cancels[i]()
			if err := <-calls[i]; !errors.Is(err, context.Canceled) {
				t.Fatalf("caller %d: err = %v, want canceled", i, err)
			}
		}
		synctest.Wait()
		close(p.gate)
		if err := <-last; err != nil {
			t.Fatal(err)
		}
		wantLists(t, p, 2)
	})
}

func fill(t *testing.T, c *cache.Cache, clk *clock) {
	t.Helper()
	for i := range limit {
		list(t, c, provider.Page{Token: strconv.Itoa(i)})
		clk.t = clk.t.Add(1)
	}
}

func TestFullCacheDropsTheOldestPage(t *testing.T) {
	p, clk, c := setup()
	fill(t, c, clk)
	list(t, c, provider.Page{Token: "extra"})
	wantLists(t, p, limit+1)
	list(t, c, provider.Page{Token: "extra"})
	list(t, c, provider.Page{Token: "1"})
	wantLists(t, p, limit+1)
	list(t, c, provider.Page{Token: "0"})
	wantLists(t, p, limit+2)
}

func TestFullCacheDropsAFailedPageFirst(t *testing.T) {
	p, clk, c := setup()
	for i := range limit - 1 {
		list(t, c, provider.Page{Token: strconv.Itoa(i)})
		clk.t = clk.t.Add(1)
	}
	p.fail.Store(true)
	if _, _, err := c.ListServices(t.Context(), provider.Page{Token: "bad"}); err == nil {
		t.Fatal("the provider error was lost")
	}
	p.fail.Store(false)
	list(t, c, provider.Page{Token: "extra"})
	list(t, c, provider.Page{Token: "0"})
	wantLists(t, p, limit+1)
}

func TestBusyPagesAreNotDropped(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p, _, c := setup()
		p.gate = make(chan struct{})
		var calls []<-chan error
		for i := range limit + 1 {
			calls = append(calls, ask(t.Context(), c, provider.Page{Token: strconv.Itoa(i)}))
			synctest.Wait()
		}
		wantLists(t, p, limit+1)
		calls = append(calls, ask(t.Context(), c, provider.Page{Token: "0"}))
		synctest.Wait()
		wantLists(t, p, limit+1)
		close(p.gate)
		for _, call := range calls {
			if err := <-call; err != nil {
				t.Error(err)
			}
		}
	})
}
