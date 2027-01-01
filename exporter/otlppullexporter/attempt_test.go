package otlppullexporter

import (
	"bytes"
	"context"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.uber.org/goleak"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestMain(m *testing.M) { goleak.VerifyTestMain(m) }

func TestConcurrentClaims(t *testing.T) {
	r := &rendezvous{active: make(map[string]*attempt)}
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- r.deliver(ctx, wire.Signal_LOGS, []byte("payload")) }()
	require.Eventually(t, func() bool {
		r.mu.Lock()
		defer r.mu.Unlock()
		return len(r.active) == 1
	}, time.Second, time.Millisecond)
	wrong, err := r.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_METRICS})
	require.NoError(t, err)
	require.Empty(t, wrong.AttemptId, "wrong signal must not claim an attempt")
	var wg sync.WaitGroup
	ids := make(chan string, 32)
	for range cap(ids) {
		wg.Go(func() {
			resp, err := r.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_LOGS})
			if err != nil {
				t.Error(err)
				return
			}
			if resp.AttemptId != "" {
				ids <- resp.AttemptId
			}
		})
	}
	wg.Wait()
	require.Len(t, ids, 1)
	id := <-ids
	cancel()
	require.ErrorIs(t, <-done, context.Canceled)
	_, err = r.ReportResult(t.Context(), &wire.ReportResultRequest{AttemptId: id, Result: wire.Result_ACCEPTED})
	require.Equal(t, codes.NotFound, status.Code(err))
	require.Empty(t, r.active)
}

func TestShutdownWithUnreportedAttempt(t *testing.T) {
	exp, _, client := startMetrics(t, func(cfg *Config) {
		cfg.Timeout = time.Minute
		cfg.Retry.MaxElapsedTime = 0
	})
	require.NoError(t, exp.ConsumeMetrics(t.Context(), metric("shutdown")))
	pull(t, client)
	start := time.Now()
	require.NoError(t, exp.Shutdown(t.Context()))
	require.Less(t, time.Since(start), time.Second)
}

func TestPayloadLimit(t *testing.T) {
	exp, _, client := startMetrics(t, func(cfg *Config) {
		cfg.Queue.Get().WaitForResult = true
		cfg.Timeout = 10 * time.Second
	})
	md := metric("large")
	md.ResourceMetrics().At(0).Resource().Attributes().PutEmptyBytes("data").FromRaw(make([]byte, wire.MaxPayload))
	require.True(t, consumererror.IsPermanent(exp.ConsumeMetrics(t.Context(), md)))
	md = metric("near_limit")
	md.ResourceMetrics().At(0).Resource().Attributes().PutEmptyBytes("data").FromRaw(make([]byte, wire.MaxPayload-512))
	done := make(chan error, 1)
	go func() { done <- exp.ConsumeMetrics(t.Context(), md) }()
	resp := pull(t, client)
	require.Greater(t, len(resp.Payload), wire.MaxPayload-512)
	require.Equal(t, codes.OK, report(t, client, resp.AttemptId, wire.Result_ACCEPTED))
	require.NoError(t, <-done)
}

func TestParallelDelivery(t *testing.T) {
	exp, _, client := startMetrics(t, func(cfg *Config) { cfg.Queue.Get().NumConsumers = 2 })
	require.NoError(t, exp.ConsumeMetrics(t.Context(), metric("a")))
	require.NoError(t, exp.ConsumeMetrics(t.Context(), metric("b")))
	a, b := pull(t, client), pull(t, client)
	require.NotEqual(t, a.AttemptId, b.AttemptId, "parallel requests must have distinct attempt IDs")
	require.False(t, bytes.Equal(a.Payload, b.Payload), "parallel requests must have distinct payloads")
	for _, resp := range []*wire.PullResponse{b, a} {
		req := pmetricotlp.NewExportRequest()
		require.NoError(t, req.UnmarshalProto(resp.Payload))
		require.Equal(t, 1, req.Metrics().DataPointCount())
		require.Equal(t, codes.OK, report(t, client, resp.AttemptId, wire.Result_ACCEPTED))
	}
}

func TestLostReportResponse(t *testing.T) {
	exp, _, client := startMetrics(t, func(cfg *Config) { cfg.Queue.Get().WaitForResult = true })
	done := make(chan error, 1)
	go func() { done <- exp.ConsumeMetrics(t.Context(), metric("lost")) }()
	resp := pull(t, client)
	// Simulate loss after server completion by discarding the reply.
	_, err := client.ReportResult(t.Context(), &wire.ReportResultRequest{AttemptId: resp.AttemptId, Result: wire.Result_ACCEPTED})
	require.NoError(t, err)
	require.NoError(t, <-done)
	require.Equal(t, codes.NotFound, report(t, client, resp.AttemptId, wire.Result_RETRYABLE))
}
