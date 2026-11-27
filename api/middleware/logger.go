package middleware

import (
	"net/url"
	"regexp"
	"time"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
)

// botTokenPath matches the Telegram-style /bot<TOKEN>/ prefix used by Apple Shortcuts.
var botTokenPath = regexp.MustCompile(`^/bot[^/]+/`)

// Logger records each request. Successful requests are logged at debug level so
// dashboard polling does not flood the app log; secrets are never logged.
func Logger(log *zap.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()

		status := c.Writer.Status()
		level := zapcore.DebugLevel
		switch {
		case status >= 500:
			level = zapcore.ErrorLevel
		case status >= 400:
			level = zapcore.WarnLevel
		}
		if ce := log.Check(level, "HTTP request"); ce != nil {
			ce.Write(
				zap.String("method", c.Request.Method),
				zap.String("path", redactPath(c.Request.URL.Path)),
				zap.String("query", redactQuery(c.Request.URL.RawQuery)),
				zap.Int("status", status),
				zap.Duration("latency", time.Since(start)),
				zap.String("client_ip", c.ClientIP()),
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
