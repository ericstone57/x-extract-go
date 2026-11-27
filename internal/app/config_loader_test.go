package app

import (
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/yourusername/x-extract-go/internal/domain"
)

func TestValidateConfigRequiresTokenBeyondLoopback(t *testing.T) {
	for host, needsToken := range map[string]bool{
		"localhost": false, "127.0.0.1": false, "::1": false, "[::1]": false,
		"0.0.0.0": true, "": true, "192.168.1.5": true, "nas.local": true,
	} {
		config := domain.DefaultConfig()
		config.Server.Host = host
		config.Queue.DatabasePath = "queue.db"
		err := validateConfig(config)
		if needsToken {
			require.Error(t, err, host)
			config.Remote.AuthToken = "secret"
			require.NoError(t, validateConfig(config), host)
		} else {
			require.NoError(t, err, host)
		}
	}
}
