package otlppullexporter

import (
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/confmap"
	"go.opentelemetry.io/collector/confmap/confmaptest"
)

func TestFactoryDefaults(t *testing.T) {
	factory := NewFactory()
	require.Equal(t, "otlp_pull", factory.Type().String())
	require.Equal(t, component.StabilityLevelDevelopment, factory.MetricsStability())
	require.Equal(t, component.StabilityLevelDevelopment, factory.LogsStability())
	require.Equal(t, component.StabilityLevelDevelopment, factory.TracesStability())

	cfg := factory.CreateDefaultConfig().(*Config)
	require.NoError(t, componenttest.CheckConfigStruct(cfg))
	require.NoError(t, confmap.Validate(cfg))
	require.Equal(t, "127.0.0.1:14317", cfg.NetAddr.Endpoint)
	require.EqualValues(t, 1, cfg.MaxRecvMsgSizeMiB)
	require.EqualValues(t, 32, cfg.MaxConcurrentStreams)
	require.Equal(t, 10*time.Second, cfg.Timeout)

	require.True(t, cfg.Queue.HasValue())
	queue := cfg.Queue.Get()
	require.Equal(t, "requests", queue.Sizer.String())
	require.Equal(t, int64(128), queue.QueueSize)
	require.Equal(t, 2, queue.NumConsumers)
	require.False(t, queue.BlockOnOverflow)
	require.False(t, queue.WaitForResult)
	require.False(t, queue.StorageID.HasValue())

	require.True(t, cfg.Retry.Enabled)
	require.Equal(t, 5*time.Second, cfg.Retry.InitialInterval)
	require.Equal(t, 30*time.Second, cfg.Retry.MaxInterval)
	require.Equal(t, 5*time.Minute, cfg.Retry.MaxElapsedTime)
	require.Equal(t, 1.5, cfg.Retry.Multiplier)
	require.Equal(t, 0.5, cfg.Retry.RandomizationFactor)
}

func TestExporterYAML(t *testing.T) {
	cm, err := confmaptest.LoadConf("testdata/config.yaml")
	require.NoError(t, err)
	factory := NewFactory()
	for _, tc := range []struct {
		name            string
		decodeError     string
		validationError string
	}{
		{name: "otlp_pull"},
		{name: "otlp_pull/direct"},
		{name: "otlp_pull/unknown", decodeError: "queue_szie"},
		{name: "otlp_pull/endpoint", validationError: "endpoint and positive timeout"},
		{name: "otlp_pull/timeout", validationError: "endpoint and positive timeout"},
		{name: "otlp_pull/queue_size", validationError: "queue_size value must be greater than 0"},
		{name: "otlp_pull/no_consumers", validationError: "num_consumers value must be greater than 0"},
		{name: "otlp_pull/too_many_consumers", validationError: "num_consumers must not exceed 64"},
		{name: "otlp_pull/storage_wait", validationError: "wait_for_result"},
		{name: "otlp_pull/batch", validationError: "max_size"},
		{name: "otlp_pull/retry", validationError: "max_elapsed_time"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sub, err := cm.Sub("exporters::" + tc.name)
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
			if tc.name == "otlp_pull/direct" {
				require.False(t, cfg.Queue.HasValue())
				require.False(t, cfg.Retry.Enabled)
				require.Equal(t, 10*time.Second, cfg.Timeout)
				return
			}
			require.Equal(t, "127.0.0.1:14318", cfg.NetAddr.Endpoint)
			require.Equal(t, 20*time.Second, cfg.Timeout)
			require.True(t, cfg.Queue.HasValue())
			queue := cfg.Queue.Get()
			require.Equal(t, int64(256), queue.QueueSize)
			require.Equal(t, 64, queue.NumConsumers)
			require.True(t, queue.BlockOnOverflow)
			require.True(t, queue.Batch.HasValue())
			batch := queue.Batch.Get()
			require.Equal(t, "items", batch.Sizer.String())
			require.Equal(t, int64(2), batch.MinSize)
			require.Equal(t, int64(4), batch.MaxSize)
			require.Equal(t, time.Second, batch.FlushTimeout)
			require.True(t, cfg.Retry.Enabled)
			require.Equal(t, 200*time.Millisecond, cfg.Retry.InitialInterval)
			require.Equal(t, time.Second, cfg.Retry.MaxInterval)
			require.Zero(t, cfg.Retry.MaxElapsedTime)
		})
	}
}
