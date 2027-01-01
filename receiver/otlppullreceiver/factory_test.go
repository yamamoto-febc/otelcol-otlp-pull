package otlppullreceiver

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	"go.opentelemetry.io/collector/receiver/receivertest"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestFactory(t *testing.T) {
	factory := NewFactory()
	require.Equal(t, "otlp_pull", factory.Type().String())
	require.Equal(t, component.StabilityLevelDevelopment, factory.MetricsStability())
	require.Equal(t, component.StabilityLevelDevelopment, factory.LogsStability())
	require.Equal(t, component.StabilityLevelDevelopment, factory.TracesStability())
}

func TestFactoryConsumption(t *testing.T) {
	factory := NewFactory()
	cfg := factory.CreateDefaultConfig().(*Config)
	cfg.Endpoint = "127.0.0.1:14317"
	settings := receivertest.NewNopSettings(factory.Type())

	for _, tc := range []struct {
		name   string
		err    error
		result wire.Result
	}{
		{"accepted", nil, wire.Result_ACCEPTED},
		{"retryable", errors.New("busy"), wire.Result_RETRYABLE},
		{"permanent", consumererror.NewPermanent(errors.New("rejected")), wire.Result_PERMANENT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			check := func(t *testing.T, p *poller, signal wire.Signal, payload []byte) {
				t.Helper()
				require.Equal(t, signal, p.signal)
				var reports int
				client := testClient{
					pull: func(context.Context) (*wire.PullResponse, error) {
						return &wire.PullResponse{AttemptId: "attempt", Payload: payload}, nil
					},
					report: func(_ context.Context, req *wire.ReportResultRequest) error {
						reports++
						require.Equal(t, "attempt", req.AttemptId, "report must identify the original attempt")
						require.Equal(t, tc.result, req.Result)
						return nil
					},
				}
				found, err := p.once(t.Context(), client)
				require.NoError(t, err)
				require.True(t, found)
				require.Equal(t, 1, reports)
			}

			t.Run("metrics", func(t *testing.T) {
				req := pmetricotlp.NewExportRequest()
				metric := req.Metrics().ResourceMetrics().AppendEmpty().ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
				metric.SetName("temperature")
				metric.SetEmptyGauge().DataPoints().AppendEmpty().SetIntValue(42)
				payload, err := req.MarshalProto()
				require.NoError(t, err)
				calls := 0
				next, err := consumer.NewMetrics(func(_ context.Context, data pmetric.Metrics) error {
					calls++
					require.Equal(t, 1, data.DataPointCount())
					got := data.ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0)
					require.Equal(t, "temperature", got.Name())
					require.Equal(t, int64(42), got.Gauge().DataPoints().At(0).IntValue())
					return tc.err
				})
				require.NoError(t, err)
				rec, err := factory.CreateMetrics(t.Context(), settings, cfg, next)
				require.NoError(t, err)
				check(t, rec.(*poller), wire.Signal_METRICS, payload)
				require.Equal(t, 1, calls)
			})

			t.Run("logs", func(t *testing.T) {
				req := plogotlp.NewExportRequest()
				record := req.Logs().ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty().LogRecords().AppendEmpty()
				record.Body().SetStr("ready")
				payload, err := req.MarshalProto()
				require.NoError(t, err)
				calls := 0
				next, err := consumer.NewLogs(func(_ context.Context, data plog.Logs) error {
					calls++
					require.Equal(t, 1, data.LogRecordCount())
					got := data.ResourceLogs().At(0).ScopeLogs().At(0).LogRecords().At(0)
					require.Equal(t, "ready", got.Body().Str())
					return tc.err
				})
				require.NoError(t, err)
				rec, err := factory.CreateLogs(t.Context(), settings, cfg, next)
				require.NoError(t, err)
				check(t, rec.(*poller), wire.Signal_LOGS, payload)
				require.Equal(t, 1, calls)
			})

			t.Run("traces", func(t *testing.T) {
				req := ptraceotlp.NewExportRequest()
				span := req.Traces().ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans().AppendEmpty()
				span.SetName("request")
				payload, err := req.MarshalProto()
				require.NoError(t, err)
				calls := 0
				next, err := consumer.NewTraces(func(_ context.Context, data ptrace.Traces) error {
					calls++
					require.Equal(t, 1, data.SpanCount())
					got := data.ResourceSpans().At(0).ScopeSpans().At(0).Spans().At(0)
					require.Equal(t, "request", got.Name())
					return tc.err
				})
				require.NoError(t, err)
				rec, err := factory.CreateTraces(t.Context(), settings, cfg, next)
				require.NoError(t, err)
				check(t, rec.(*poller), wire.Signal_TRACES, payload)
				require.Equal(t, 1, calls)
			})
		})
	}
}
