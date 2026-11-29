package app

import (
	"strings"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"github.com/ton-connect/bridge/internal/utils"
	"golang.org/x/time/rate"
)

const messagePath = "/bridge/message"

// UseRealClientIP makes echo's RealIP use the trusted-proxy extractor, so the rate limiter, the access
// log and the connection limit all agree on one client address.
func UseRealClientIP(e *echo.Echo, extractor *utils.RealIPExtractor) {
	e.IPExtractor = extractor.Extract
}

// MessageRateLimiter limits /bridge/message to rps requests per second per client IP.
func MessageRateLimiter(rps int) echo.MiddlewareFunc {
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Skipper: func(c echo.Context) bool {
			return skipMessageLimit(c)
		},
		Store: middleware.NewRateLimiterMemoryStore(rate.Limit(rps)),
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
		Store: middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
			Rate:  rate.Limit(rps),
			Burst: max(burst, rps),
		}),
	})
}

// IsNonBrowserUserAgent reports whether the User-Agent lacks the Mozilla/ token every browser and
// webview sends, which is how HTTP libraries and an absent header look.
func IsNonBrowserUserAgent(userAgent string) bool {
	return !strings.HasPrefix(userAgent, "Mozilla/")
}

func skipMessageLimit(c echo.Context) bool {
	return c.Path() != messagePath || SkipRateLimitsByToken(c.Request())
}
