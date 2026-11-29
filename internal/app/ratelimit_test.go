package app

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/labstack/echo/v4"
	"github.com/ton-connect/bridge/internal/utils"
)

const (
	browserUA = "Mozilla/5.0 (iPhone; CPU iPhone OS 18_7 like Mac OS X) AppleWebKit/605.1.15"
	scriptUA  = "Python/3.12 aiohttp/3.14.5"
	proxyAddr = "10.0.0.7:4711"
)

func newLimitedEcho(t *testing.T, rps, nonBrowserRPS, nonBrowserBurst int) *echo.Echo {
	t.Helper()
	extractor, err := utils.NewRealIPExtractor([]string{"10.0.0.0/16"})
	if err != nil {
		t.Fatalf("failed to create RealIPExtractor: %v", err)
	}
	e := echo.New()
	UseRealClientIP(e, extractor)
	e.Use(MessageRateLimiter(rps))
	e.Use(NonBrowserMessageRateLimiter(nonBrowserRPS, nonBrowserBurst))
	ok := func(c echo.Context) error { return c.String(http.StatusOK, c.RealIP()) }
	e.POST(messagePath, ok)
	e.POST("/bridge/verify", ok)
	return e
}

func post(e *echo.Echo, path, forwardedFor, userAgent string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, nil)
	req.RemoteAddr = proxyAddr
	req.Header.Set("X-Forwarded-For", forwardedFor)
	if userAgent != "" {
		req.Header.Set("User-Agent", userAgent)
	}
	rec := httptest.NewRecorder()
	e.ServeHTTP(rec, req)
	return rec
}

func countOK(e *echo.Echo, n int, forwardedFor func(i int) string, userAgent string) int {
	ok := 0
	for i := 0; i < n; i++ {
		if post(e, messagePath, forwardedFor(i), userAgent).Code == http.StatusOK {
			ok++
		}
	}
	return ok
}

func viaProxy(upstream, client string) string {
	if upstream == "" {
		return client
	}
	return upstream + ", " + client
}

func TestRealIPUsesTrustedProxyExtractor(t *testing.T) {
	e := newLimitedEcho(t, 1000, 0, 0)
	got := post(e, "/bridge/verify", viaProxy("192.0.2.77", "198.51.100.9"), browserUA).Body.String()
	if got != "198.51.100.9" {
		t.Fatalf("RealIP = %q, want the address the proxy appended", got)
	}
}

func TestMessageRateLimiterBucketPerClient(t *testing.T) {
	e := newLimitedEcho(t, 3, 0, 0)
	sameClient := func(i int) string {
		return viaProxy("192.0.2."+string(rune('0'+i%10)), "198.51.100.9")
	}
	if got := countOK(e, 20, sameClient, browserUA); got != 3 {
		t.Fatalf("one client got %d of 20 requests through, want the burst of 3", got)
	}
	other := func(int) string { return viaProxy("", "198.51.100.10") }
	if got := countOK(e, 1, other, browserUA); got != 1 {
		t.Fatalf("a different client was limited by its neighbour's traffic")
	}
}

func TestNonBrowserMessageRateLimiter(t *testing.T) {
	client := func(int) string { return viaProxy("", "198.51.100.9") }

	e := newLimitedEcho(t, 1000, 2, 5)
	if got := countOK(e, 50, client, scriptUA); got != 5 {
		t.Fatalf("script client got %d of 50 through, want the burst of 5", got)
	}
	if got := countOK(e, 50, client, browserUA); got != 50 {
		t.Fatalf("browser client from the same address got %d of 50 through, want all", got)
	}

	e = newLimitedEcho(t, 1000, 2, 5)
	if got := countOK(e, 50, client, ""); got != 5 {
		t.Fatalf("client without User-Agent got %d of 50 through, want the burst of 5", got)
	}

	e = newLimitedEcho(t, 1000, 2, 5)
	for i := 0; i < 50; i++ {
		if code := post(e, "/bridge/verify", client(i), scriptUA).Code; code != http.StatusOK {
			t.Fatalf("request %d to another route answered %d, want it unlimited", i, code)
		}
	}

	e = newLimitedEcho(t, 1000, 0, 5)
	if got := countOK(e, 50, client, scriptUA); got != 50 {
		t.Fatalf("disabled limiter let %d of 50 through, want all", got)
	}
}
