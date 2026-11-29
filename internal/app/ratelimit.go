package app

import (
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/ton-connect/bridge/internal/utils"
	"golang.org/x/time/rate"
)

const (
	messagePath       = "/bridge/message"
	skipRateLimitsKey = "skip_rate_limits"
)

// UseRealClientIP makes echo's RealIP use the trusted-proxy extractor, so the rate limiter, the access
// log and the connection limit all agree on one client address.
func UseRealClientIP(e *echo.Echo, extractor *utils.RealIPExtractor) {
	e.IPExtractor = extractor.Extract
}

// UseMessageRateLimits installs both /bridge/message limiters. The tighter one runs first so a request
// it rejects does not spend the shared per-address budget.
func UseMessageRateLimits(e *echo.Echo, rps, burst, nonBrowserRPS, nonBrowserBurst int) {
	e.Use(NonBrowserMessageRateLimiter(nonBrowserRPS, nonBrowserBurst))
	e.Use(MessageRateLimiter(rps, burst))
}

// MessageRateLimiter limits /bridge/message to rps requests per second per client IP, with a burst
// that is never lower than rps.
func MessageRateLimiter(rps, burst int) echo.MiddlewareFunc {
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Skipper: skipMessageLimit,
		Store:   newMemoryStore(rps, burst),
	})
}

// NonBrowserMessageRateLimiter adds a tighter per-IP limit on /bridge/message for clients that do not
// identify as a browser or a wallet webview. A non-positive rps disables it.
func NonBrowserMessageRateLimiter(rps, burst int) echo.MiddlewareFunc {
	if rps <= 0 {
		return func(next echo.HandlerFunc) echo.HandlerFunc { return next }
	}
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Skipper: func(c echo.Context) bool {
			return skipMessageLimit(c) || !IsNonBrowserUserAgent(c.Request().UserAgent())
		},
		Store: newMemoryStore(rps, burst),
	})
}

func newMemoryStore(rps, burst int) *middleware.RateLimiterMemoryStore {
	return middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
		Rate:  rate.Limit(rps),
		Burst: max(burst, rps),
	})
}

// SkipRateLimits reports whether the request carries a bypass token. The answer is cached on the
// context so the token usage metric counts a request once, however many limiters ask.
func SkipRateLimits(c echo.Context) bool {
	if skip, ok := c.Get(skipRateLimitsKey).(bool); ok {
		return skip
	}
	skip := SkipRateLimitsByToken(c.Request())
	c.Set(skipRateLimitsKey, skip)
	return skip
}

// IsNonBrowserUserAgent reports whether the User-Agent lacks the Mozilla/ token every browser and
// webview sends, which is how HTTP libraries and an absent header look.
func IsNonBrowserUserAgent(userAgent string) bool {
	return !strings.HasPrefix(userAgent, "Mozilla/")
}

func skipMessageLimit(c echo.Context) bool {
	return c.Path() != messagePath || SkipRateLimits(c)
}
