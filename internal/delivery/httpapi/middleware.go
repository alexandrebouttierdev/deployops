package httpapi

import (
	"crypto/rand"
	"log/slog"
	"net/http"
	"regexp"
	"runtime/debug"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"

	"deployops/internal/logging"
	"deployops/internal/metrics"
)

// RequestIDHeader carries the correlation identifier in requests and responses.
const RequestIDHeader = "X-Request-ID"

var validRequestID = regexp.MustCompile(`^[A-Za-z0-9._:-]{1,128}$`)

// requestID reuses a well-formed incoming identifier or generates one, then
// exposes it in the response and in the request context.
func requestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(RequestIDHeader)
		if !validRequestID.MatchString(id) {
			id = rand.Text()
		}
		c.Header(RequestIDHeader, id)
		c.Request = c.Request.WithContext(logging.WithRequestID(c.Request.Context(), id))
		c.Next()
	}
}

// accessLog logs one record per request. The query string is deliberately
// omitted because it may contain tokens. Probe endpoints log at debug level to
// avoid flooding the logs.
func accessLog(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		level := slog.LevelInfo
		switch status := c.Writer.Status(); {
		case status >= http.StatusInternalServerError:
			level = slog.LevelError
		case c.Request.URL.Path == "/health" || c.Request.URL.Path == "/ready" || c.Request.URL.Path == "/metrics":
			level = slog.LevelDebug
		}
		logger.Log(c.Request.Context(), level, "http request",
			"method", c.Request.Method,
			"path", c.Request.URL.Path,
			"status", c.Writer.Status(),
			"duration_ms", time.Since(start).Milliseconds(),
			"client_ip", c.ClientIP(),
		)
	}
}

// recovery converts a panic into a normalized 500 response and logs it with
// its stack trace.
func recovery(logger *slog.Logger) gin.HandlerFunc {
	return gin.CustomRecoveryWithWriter(nil, func(c *gin.Context, recovered any) {
		logger.ErrorContext(c.Request.Context(), "panic recovered",
			"panic", recovered,
			"stack", string(debug.Stack()),
		)
		abortWithError(c, http.StatusInternalServerError, CodeInternal, internalErrorMessage, nil)
	})
}

// requestMetrics counts requests and observes their latency per route
// template (bounded cardinality: unknown paths share one label).
func requestMetrics(reg *metrics.Registry) gin.HandlerFunc {
	requests := reg.Counter("deployops_http_requests_total", "HTTP requests by method, route and status.")
	latency := reg.Histogram("deployops_http_request_duration_seconds", "HTTP request latency by method and route.", metrics.DefaultBuckets)
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		route := c.FullPath()
		if route == "" {
			route = "unmatched"
		}
		requests.Inc(metrics.Labels("method", c.Request.Method, "route", route, "status", strconv.Itoa(c.Writer.Status())))
		latency.Observe(metrics.Labels("method", c.Request.Method, "route", route), time.Since(start).Seconds())
	}
}
