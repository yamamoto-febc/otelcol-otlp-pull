package otlppullreceiver

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/confmaptest"
)

func TestDefaultConfig(t *testing.T) {
	cfg := NewFactory().CreateDefaultConfig().(*Config)
	require.NoError(t, componenttest.CheckConfigStruct(cfg))
	require.Empty(t, cfg.Endpoint)
	require.Empty(t, cfg.Endpoints)
	require.False(t, cfg.TLS.Insecure)
	require.Equal(t, time.Second, cfg.PollInterval)
	require.Equal(t, 5*time.Second, cfg.Timeout)
	require.ErrorContains(t, confmap.Validate(cfg), "configure either endpoint")
}

func TestReceiverYAML(t *testing.T) {
	cm, err := confmaptest.LoadConf("testdata/config.yaml")
	require.NoError(t, err)
	factory := NewFactory()
	for _, tc := range []struct {
		name            string
		decodeError     string
		validationError string
	}{
		{name: "otlp_pull"},
		{name: "otlp_pull/multi"},
		{name: "otlp_pull/unknown", decodeError: "poll_intervall"},
		{name: "otlp_pull/missing", validationError: "configure either endpoint"},
		{name: "otlp_pull/both", validationError: "configure either endpoint"},
		{name: "otlp_pull/duplicate", validationError: "nonempty and unique"},
		{name: "otlp_pull/invalid_endpoint", validationError: "missing port"},
		{name: "otlp_pull/timeout", validationError: "positive poll_interval and timeout"},
		{name: "otlp_pull/interval", validationError: "positive poll_interval and timeout"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub, err := cm.Sub("receivers::" + tc.name)
			require.NoError(t, err)
			cfg := factory.CreateDefaultConfig().(*Config)
			err = sub.Unmarshal(cfg)
			if tc.decodeError != "" {
				require.ErrorContains(t, err, tc.decodeError)
				return
			}
			require.NoError(t, err)
			err = confmap.Validate(cfg)
			if tc.validationError != "" {
				require.ErrorContains(t, err, tc.validationError)
				return
			}
			require.NoError(t, err)
			if tc.name == "otlp_pull" {
				require.Equal(t, "127.0.0.1:14317", cfg.Endpoint)
				require.False(t, cfg.TLS.Insecure)
				require.Equal(t, time.Second, cfg.PollInterval)
				require.Equal(t, 5*time.Second, cfg.Timeout)
				return
			}
			require.Equal(t, []string{"127.0.0.1:14317", "127.0.0.1:14318"}, cfg.Endpoints)
			require.True(t, cfg.TLS.Insecure)
			require.Equal(t, 200*time.Millisecond, cfg.PollInterval)
			require.Equal(t, 3*time.Second, cfg.Timeout)
		})
	}
}
