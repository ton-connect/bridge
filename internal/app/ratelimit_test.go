package app

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/synctest"

	"github.com/labstack/echo/v4"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/ton-connect/bridge/internal/config"
	"github.com/ton-connect/bridge/internal/utils"
)

const (
	browserUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15"
	scriptUA  = "Python/3.12 aiohttp/3.14.5"
	proxyAddr = "10.0.0.7:4711"
)

type limits struct {
	rps, burst, nonBrowserRPS, nonBrowserBurst int
}

func newLimitedEcho(t *testing.T, l limits) *echo.Echo {
	t.Helper()
	extractor, err := utils.NewRealIPExtractor([]string{"10.0.0.0/16"})
	if err != nil {
		t.Fatalf("failed to create RealIPExtractor: %v", err)
	}
	e := echo.New()
	UseRealClientIP(e, extractor)
	UseMessageRateLimits(e, l.rps, l.burst, l.nonBrowserRPS, l.nonBrowserBurst)
	ok := func(c echo.Context) error { return c.String(http.StatusOK, c.RealIP()) }
	e.POST(messagePath, ok)
	e.POST("/bridge/verify", ok)
	return e
}

func post(e *echo.Echo, path, userAgent string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.RemoteAddr = proxyAddr
	for name, values := range header {
		req.Header[name] = values
	}
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func forwardedFor(chain string) http.Header {
	return http.Header{"X-Forwarded-For": {chain}}
}

func countOK(e *echo.Echo, n int, userAgent string, header func(i int) http.Header) int {
	ok := 0
	for i := 0; i < n; i++ {
		if post(e, messagePath, userAgent, header(i)).Code == http.StatusOK {
			ok++
		}
	}
	return ok
}

func from(client string) func(int) http.Header {
	return func(int) http.Header { return forwardedFor(client) }
}

func TestRealIPUsesTrustedProxyExtractor(t *testing.T) {
	e := newLimitedEcho(t, limits{rps: 1000})
	got := post(e, "/bridge/verify", browserUA, forwardedFor("192.0.2.77, 198.51.100.9")).Body.String()
	if got != "198.51.100.9" {
		t.Fatalf("RealIP = %q, want the address the proxy appended", got)
	}
}

func TestMessageRateLimiterBucketPerClient(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newLimitedEcho(t, limits{rps: 3})
		sameClient := func(i int) http.Header {
			return forwardedFor("192.0.2." + string(rune('0'+i%10)) + ", 198.51.100.9")
		}
		if got := countOK(e, 20, browserUA, sameClient); got != 3 {
			t.Fatalf("one client got %d of 20 requests through, want the burst of 3", got)
		}
		if got := countOK(e, 1, browserUA, from("198.51.100.10")); got != 1 {
			t.Fatalf("a different client was limited by its neighbour's traffic")
		}
	})
}

func TestMessageRateLimiterBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newLimitedEcho(t, limits{rps: 2, burst: 7})
		if got := countOK(e, 20, browserUA, from("198.51.100.9")); got != 7 {
			t.Fatalf("got %d of 20 requests through, want the burst of 7", got)
		}
	})
}

func TestNonBrowserMessageRateLimiter(t *testing.T) {
	client := from("198.51.100.9")
	strict := limits{rps: 1000, nonBrowserRPS: 2, nonBrowserBurst: 5}

	synctest.Test(t, func(t *testing.T) {
		e := newLimitedEcho(t, strict)
		if got := countOK(e, 50, scriptUA, client); got != 5 {
			t.Fatalf("script client got %d of 50 through, want the burst of 5", got)
		}
		if got := countOK(e, 50, browserUA, client); got != 50 {
			t.Fatalf("browser client from the same address got %d of 50 through, want all", got)
		}

		e = newLimitedEcho(t, strict)
		if got := countOK(e, 50, "", client); got != 5 {
			t.Fatalf("client without User-Agent got %d of 50 through, want the burst of 5", got)
		}

		e = newLimitedEcho(t, strict)
		for i := 0; i < 50; i++ {
			if code := post(e, "/bridge/verify", scriptUA, client(i)).Code; code != http.StatusOK {
				t.Fatalf("request %d to another route answered %d, want it unlimited", i, code)
			}
		}

		e = newLimitedEcho(t, limits{rps: 1000, nonBrowserBurst: 5})
		if got := countOK(e, 50, scriptUA, client); got != 50 {
			t.Fatalf("disabled limiter let %d of 50 through, want all", got)
		}
	})
}

func TestNonBrowserRejectionsLeaveSharedBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		e := newLimitedEcho(t, limits{rps: 10, nonBrowserRPS: 2, nonBrowserBurst: 2})
		client := from("198.51.100.9")
		if got := countOK(e, 10, scriptUA, client); got != 2 {
			t.Fatalf("script client got %d of 10 through, want 2", got)
		}
		if got := countOK(e, 10, browserUA, client); got != 8 {
			t.Fatalf("browser client behind the same address got %d of 10 through, want the 8 left in the shared budget", got)
		}
	})
}

func TestBypassTokenCountedOncePerRequest(t *testing.T) {
	const token = "ratelimit-test-token"
	previous := config.Config.RateLimitsByPassToken
	config.Config.RateLimitsByPassToken = []string{token}
	t.Cleanup(func() { config.Config.RateLimitsByPassToken = previous })

	e := newLimitedEcho(t, limits{rps: 1, nonBrowserRPS: 1})
	header := http.Header{"X-Forwarded-For": {"198.51.100.9"}, "Authorization": {"Bearer " + token}}
	before := testutil.ToFloat64(TokenUsageMetric.WithLabelValues(token))
	for i := 0; i < 5; i++ {
		if code := post(e, messagePath, scriptUA, header).Code; code != http.StatusOK {
			t.Fatalf("request %d with a bypass token answered %d", i, code)
		}
	}
	if got := testutil.ToFloat64(TokenUsageMetric.WithLabelValues(token)) - before; got != 5 {
		t.Fatalf("token usage grew by %v over 5 requests, want 5", got)
	}
	post(e, "/bridge/verify", scriptUA, header)
	if got := testutil.ToFloat64(TokenUsageMetric.WithLabelValues(token)) - before; got != 6 {
		t.Fatalf("token usage grew by %v after one more request to an unlimited route, want 6", got)
	}
}
