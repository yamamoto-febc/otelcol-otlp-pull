package otlppullexporter

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestBlockOnOverflow(t *testing.T) {
	exp, _, client := startMetrics(t, func(c *Config) {
		c.Queue.Get().QueueSize = 1
		c.Queue.Get().BlockOnOverflow = true
		c.Timeout = 10 * time.Second
	})
	require.NoError(t, exp.ConsumeMetrics(t.Context(), metric("held")))
	first := pull(t, client)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	require.ErrorIs(t, exp.ConsumeMetrics(ctx, metric("cancelled")), context.DeadlineExceeded)
	done := make(chan error, 1)
	go func() { done <- exp.ConsumeMetrics(t.Context(), metric("next")) }()
	select {
	case err := <-done:
		t.Fatalf("returned before space became available: %v", err)
	case <-time.After(30 * time.Millisecond):
	}
	require.Equal(t, codes.OK, report(t, client, first.AttemptId, wire.Result_ACCEPTED))
	require.NoError(t, <-done)
	next := pull(t, client)
	require.Equal(t, codes.OK, report(t, client, next.AttemptId, wire.Result_ACCEPTED))
	require.Contains(t, string(next.Payload), "next", "expected the waiting request")
}

func TestLegacyRPC(t *testing.T) {
	_, addr, _ := startMetrics(t, func(*Config) {})
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const service = "/reverseotlp.v1.ReverseTelemetryService/"
	err = conn.Invoke(ctx, service+"Pull", &wire.PullRequest{Signal: wire.Signal_METRICS}, &wire.PullResponse{})
	require.Equal(t, codes.Unimplemented, status.Code(err))
	err = conn.Invoke(ctx, service+"ReportResult", &wire.ReportResultRequest{Result: wire.Result_ACCEPTED}, &wire.ReportResultResponse{})
	require.Equal(t, codes.Unimplemented, status.Code(err))
}

func TestRPCConstraints(t *testing.T) {
	_, _, client := startMetrics(t, func(*Config) {})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, signal := range []wire.Signal{0, -1, 100} {
		_, err := client.Pull(ctx, &wire.PullRequest{Signal: signal})
		require.Equal(t, codes.InvalidArgument, status.Code(err))
	}
	_, err := client.ReportResult(ctx, &wire.ReportResultRequest{AttemptId: string(make([]byte, 1<<20)), Result: wire.Result_ACCEPTED})
	require.Equal(t, codes.ResourceExhausted, status.Code(err))
	_, err = client.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_METRICS})
	require.NoError(t, err)
}
