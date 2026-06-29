package middleware

import (
	"crypto/subtle"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/yourusername/x-extract-go/internal/domain"
)

const remoteTokenCookieName = "x_extract_remote_token"

// RemoteAuth protects remote-control endpoints when remote auth is configured.
func RemoteAuth(config domain.RemoteConfig) gin.HandlerFunc {
	expectedToken := strings.TrimSpace(config.AuthToken)
	if expectedToken == "" {
		return func(c *gin.Context) {
			c.Next()
		}
	}

	return func(c *gin.Context) {
		if c.Request.Method == http.MethodOptions {
			c.Next()
			return
		}

		token := bearerToken(c.GetHeader("Authorization"))
		if token == "" {
			token = c.GetHeader("X-Remote-Token")
		}
		if token == "" {
			token = c.Query("token")
		}
		if token == "" {
			if cookie, err := c.Cookie(remoteTokenCookieName); err == nil {
				token = cookie
			}
		}

		if subtle.ConstantTimeCompare([]byte(token), []byte(expectedToken)) != 1 {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "remote auth token required"})
			return
		}

		c.Next()
	}
}

func bearerToken(header string) string {
	const prefix = "Bearer "
	if strings.HasPrefix(header, prefix) {
		return strings.TrimSpace(strings.TrimPrefix(header, prefix))
	}
	return ""
}
