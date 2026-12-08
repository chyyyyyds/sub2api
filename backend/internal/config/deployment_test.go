package config

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestDeploymentDefaultsAndEnvironment(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	require.Equal(t, 3600, cfg.Server.ShutdownTimeout)
	require.False(t, cfg.Server.DeploymentControlEnabled)
	require.False(t, cfg.Server.DeploymentStandby)
	t.Setenv("SERVER_SHUTDOWN_TIMEOUT", "7200")
	t.Setenv("SERVER_DEPLOYMENT_CONTROL_ENABLED", "true")
	t.Setenv("SERVER_DEPLOYMENT_STANDBY", "true")
	cfg, err = Load()
	require.NoError(t, err)
	require.Equal(t, 7200, cfg.Server.ShutdownTimeout)
	require.True(t, cfg.Server.DeploymentControlEnabled)
	require.True(t, cfg.Server.DeploymentStandby)
}

func TestDeploymentShutdownTimeoutValidation(t *testing.T) {
	resetViperWithJWTSecret(t)
	cfg, err := Load()
	require.NoError(t, err)
	for _, value := range []int{0, -1, 86401} {
		cfg.Server.ShutdownTimeout = value
		require.EqualError(t, cfg.Validate(), "server.shutdown_timeout must be between 1 and 86400 seconds")
	}
}
