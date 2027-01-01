package otlppullexporter

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/exportertest"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/receiver/receivertest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
	"github.com/yamamoto-febc/otelcol-otlp-pull/receiver/otlppullreceiver"
)

func metric(name string) pmetric.Metrics {
	md := pmetric.NewMetrics()
	gauge := md.ResourceMetrics().AppendEmpty().ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
	gauge.SetName(name)
	gauge.SetEmptyGauge().DataPoints().AppendEmpty().SetIntValue(42)
	return md
}

func startMetrics(t *testing.T, configure func(*Config)) (exporter.Metrics, string, wire.OTLPPullServiceClient) {
	t.Helper()
	f := NewFactory()
	cfg := f.CreateDefaultConfig().(*Config)
	cfg.NetAddr.Endpoint = "127.0.0.1:0"
	cfg.Timeout = 500 * time.Millisecond
	cfg.Retry.InitialInterval = 10 * time.Millisecond
	cfg.Retry.RandomizationFactor = 0
	cfg.Retry.MaxElapsedTime = 3 * time.Second
	cfg.Queue.Get().NumConsumers = 1
	configure(cfg)
	exp, err := f.CreateMetrics(t.Context(), exportertest.NewNopSettings(f.Type()), cfg)
	require.NoError(t, err)
	require.NoError(t, exp.Start(t.Context(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, exp.Shutdown(context.Background())) })
	addr := exp.(*metricsExporter).server.addr
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return exp, addr, wire.NewOTLPPullServiceClient(conn)
}

func pull(t *testing.T, client wire.OTLPPullServiceClient) *wire.PullResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for {
		resp, err := client.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_METRICS})
		require.NoError(t, err)
		if resp.AttemptId != "" {
			return resp
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func report(t *testing.T, client wire.OTLPPullServiceClient, id string, result wire.Result) codes.Code {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	_, err := client.ReportResult(ctx, &wire.ReportResultRequest{AttemptId: id, Result: result})
	return status.Code(err)
}

func TestQueueAndTimeout(t *testing.T) {
	exp, _, client := startMetrics(t, func(cfg *Config) {
		cfg.Queue.Get().QueueSize = 1
		cfg.Timeout = 150 * time.Millisecond
	})
	require.NoError(t, exp.ConsumeMetrics(t.Context(), metric("first")))
	require.ErrorIs(t, exp.ConsumeMetrics(t.Context(), metric("full")), exporterhelper.ErrQueueIsFull)
	first := pull(t, client)
	next := pull(t, client)
	require.NotEqual(t, first.AttemptId, next.AttemptId, "retry must use a new attempt ID")
	require.True(t, bytes.Equal(first.Payload, next.Payload), "retry must carry the original request")
	require.Equal(t, codes.NotFound, report(t, client, first.AttemptId, wire.Result_ACCEPTED))
	require.Equal(t, codes.InvalidArgument, report(t, client, next.AttemptId, wire.Result_RESULT_UNSPECIFIED))
	require.Equal(t, codes.OK, report(t, client, next.AttemptId, wire.Result_ACCEPTED))
	require.Equal(t, codes.NotFound, report(t, client, next.AttemptId, wire.Result_PERMANENT))
	require.Eventually(t, func() bool { return exp.ConsumeMetrics(t.Context(), metric("second")) == nil }, time.Second, 5*time.Millisecond)
}

func TestReceiverResult(t *testing.T) {
	exp, addr, _ := startMetrics(t, func(cfg *Config) { cfg.Queue.Get().WaitForResult = true })
	f := otlppullreceiver.NewFactory()
	cfg := f.CreateDefaultConfig().(*otlppullreceiver.Config)
	cfg.Endpoint = addr
	cfg.TLS.Insecure = true
	cfg.PollInterval = 10 * time.Millisecond
	type receipt struct {
		input    string
		accepted []int64
	}
	received := make(chan receipt, 4)
	first := true
	next, err := consumer.NewMetrics(func(_ context.Context, md pmetric.Metrics) error {
		gauge := md.ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0)
		got := receipt{input: gauge.Name()}
		if got.input == "reject" {
			received <- got
			return consumererror.NewPermanent(errors.New("invalid"))
		}
		for _, point := range gauge.Gauge().DataPoints().All() {
			got.accepted = append(got.accepted, point.IntValue())
			if first {
				first = false
				received <- got
				return errors.New("busy after one point")
			}
		}
		received <- got
		return nil
	})
	require.NoError(t, err)
	rec, err := f.CreateMetrics(t.Context(), receivertest.NewNopSettings(f.Type()), cfg, next)
	require.NoError(t, err)
	require.NoError(t, rec.Start(t.Context(), componenttest.NewNopHost()))
	t.Cleanup(func() { require.NoError(t, rec.Shutdown(context.Background())) })
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	request := metric("retry")
	request.ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0).Gauge().DataPoints().AppendEmpty().SetIntValue(43)
	require.NoError(t, exp.ConsumeMetrics(ctx, request))
	require.True(t, consumererror.IsPermanent(exp.ConsumeMetrics(ctx, metric("reject"))))
	require.NoError(t, exp.ConsumeMetrics(ctx, metric("next")))
	require.Len(t, received, 4)
	require.Equal(t, receipt{"retry", []int64{42}}, <-received)
	require.Equal(t, receipt{"retry", []int64{42, 43}}, <-received)
	require.Equal(t, receipt{input: "reject"}, <-received)
	require.Equal(t, receipt{"next", []int64{42}}, <-received)
}
