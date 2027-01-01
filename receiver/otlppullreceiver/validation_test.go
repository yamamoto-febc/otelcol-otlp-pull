package otlppullreceiver

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.uber.org/goleak"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestConfigValidation(t *testing.T) {
	for _, endpoints := range [][]string{nil, {""}, {"host:1", "host:1"}, {"host"}, make([]string, 65)} {
		cfg := defaultConfig().(*Config)
		cfg.Endpoints = endpoints
		require.Error(t, cfg.Validate())
	}
	cfg := defaultConfig().(*Config)
	cfg.Endpoint = "127.0.0.1:4317"
	require.NoError(t, cfg.Validate())
	cfg.Endpoints = []string{"127.0.0.1:4318"}
	require.Error(t, cfg.Validate())
	cfg.Endpoints = nil
	cfg.Timeout = 0
	require.Error(t, cfg.Validate())
	cfg.Timeout = time.Second
	cfg.PollInterval = -time.Second
	require.Error(t, cfg.Validate())
}

func TestInvalidResponse(t *testing.T) {
	for _, response := range []*wire.PullResponse{
		{Payload: []byte{1}},
		{AttemptId: "a", Payload: []byte{255}},
		{AttemptId: "b", Payload: make([]byte, wire.MaxPayload+1)},
	} {
		p := &poller{cfg: defaultConfig().(*Config)}
		p.consume = func(_ context.Context, data []byte) error {
			err := decode(pmetricotlp.NewExportRequest(), data)
			require.True(t, consumererror.IsPermanent(err))
			return err
		}
		var reported *wire.ReportResultRequest
		c := testClient{
			pull:   func(context.Context) (*wire.PullResponse, error) { return response, nil },
			report: func(_ context.Context, r *wire.ReportResultRequest) error { reported = r; return nil },
		}
		found, err := p.once(t.Context(), c)
		if response.AttemptId == "" {
			require.False(t, found)
			require.Error(t, err)
			require.Nil(t, reported)
			continue
		}
		require.True(t, found)
		require.NoError(t, err)
		require.Equal(t, response.AttemptId, reported.GetAttemptId(), "report must identify the original attempt")
		require.Equal(t, wire.Result_PERMANENT, reported.GetResult())
	}
}
