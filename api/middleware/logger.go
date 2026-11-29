package middleware

import (
	"log/slog"
	"net/url"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
)

// botTokenPath matches the Telegram-style /bot<TOKEN>/ prefix used by Apple Shortcuts.
var botTokenPath = regexp.MustCompile(`^/bot[^/]+/`)

// Logger records each request. Successful requests are logged at debug level so
// dashboard polling does not flood the app log; secrets are never logged.
func Logger(log *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		status := c.Writer.Status()
		level := slog.LevelDebug
		switch {
		case status >= 500:
			level = slog.LevelError
		case status >= 400:
			level = slog.LevelWarn
		}
		ctx := c.Request.Context()
		if log.Enabled(ctx, level) {
			log.LogAttrs(ctx, level, "HTTP request",
				slog.String("method", c.Request.Method),
				slog.String("path", redactPath(c.Request.URL.Path)),
				slog.String("query", redactQuery(c.Request.URL.RawQuery)),
				slog.Int("status", status),
				slog.Duration("latency", time.Since(start)),
				slog.String("client_ip", c.ClientIP()),
			)
		}
	}
}

func redactPath(path string) string {
	return botTokenPath.ReplaceAllString(path, "/bot<redacted>/")
}

func redactQuery(raw string) string {
	values, err := url.ParseQuery(raw)
	if err != nil || !values.Has("token") {
		return raw
	}
	values.Set("token", "<redacted>")
	return values.Encode()
}
