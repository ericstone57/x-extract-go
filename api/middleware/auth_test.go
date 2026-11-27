package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"

	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestRemoteAuthRequiresTokenWhenConfigured(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RemoteAuth(domain.RemoteConfig{AuthToken: "secret"}))
	router.GET("/protected", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	unauthorized := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	router.ServeHTTP(unauthorized, req)
	require.Equal(t, http.StatusUnauthorized, unauthorized.Code)

	authorized := httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer secret")
	router.ServeHTTP(authorized, req)
	require.Equal(t, http.StatusNoContent, authorized.Code)
}

func TestRemoteAuthAllowsRequestsWhenTokenUnset(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(RemoteAuth(domain.RemoteConfig{}))
	router.GET("/local", func(c *gin.Context) {
		c.Status(http.StatusNoContent)
	})

	recorder := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/local", nil)
	router.ServeHTTP(recorder, req)
	require.Equal(t, http.StatusNoContent, recorder.Code)
}

func TestRequestLogRedactsSecrets(t *testing.T) {
	require.Equal(t, "/bot<redacted>/sendMessage", redactPath("/bot123:abc/sendMessage"))
	require.Equal(t, "/api/v1/downloads", redactPath("/api/v1/downloads"))
	require.Equal(t, "limit=5&token=%3Credacted%3E", redactQuery("token=secret&limit=5"))
	require.Equal(t, "limit=5", redactQuery("limit=5"))
}

func TestCORSWildcardNeverAllowsCredentials(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, origins := range [][]string{nil, {"https://dash.example"}} {
		router := gin.New()
		router.Use(CORSWithOrigins(origins))
		router.GET("/x", func(c *gin.Context) { c.Status(http.StatusNoContent) })
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/x", nil)
		req.Header.Set("Origin", "https://dash.example")
		router.ServeHTTP(w, req)
		if origins == nil {
			require.Equal(t, "*", w.Header().Get("Access-Control-Allow-Origin"))
			require.Empty(t, w.Header().Get("Access-Control-Allow-Credentials"))
		} else {
			require.Equal(t, "https://dash.example", w.Header().Get("Access-Control-Allow-Origin"))
			require.Equal(t, "true", w.Header().Get("Access-Control-Allow-Credentials"))
		}
	}
}
