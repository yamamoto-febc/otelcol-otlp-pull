package otlppullexporter

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestResultAndCancel(t *testing.T) {
	for _, result := range []wire.Result{wire.Result_ACCEPTED, wire.Result_RETRYABLE, wire.Result_PERMANENT} {
		t.Run(result.String(), func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				for _, order := range []string{"result", "cancel", "concurrent"} {
					r := &rendezvous{active: make(map[string]*attempt)}
					ctx, cancel := context.WithCancel(t.Context())
					done := make(chan error, 1)
					go func() { done <- r.deliver(ctx, wire.Signal_METRICS, []byte("x")) }()
					synctest.Wait()
					resp, err := r.Pull(t.Context(), &wire.PullRequest{Signal: wire.Signal_METRICS})
					require.NoError(t, err)
					require.NotEmpty(t, resp.AttemptId)
					req := &wire.ReportResultRequest{AttemptId: resp.AttemptId, Result: result}
					if order == "cancel" {
						cancel()
					}
					if order == "concurrent" {
						go cancel()
					}
					_, err = r.ReportResult(t.Context(), req)
					cancel()
					got := <-done
					if order == "result" {
						require.NoError(t, err)
					}
					if order == "cancel" {
						require.Equal(t, codes.NotFound, status.Code(err))
					}
					if err != nil {
						require.Equal(t, codes.NotFound, status.Code(err))
						require.ErrorIs(t, got, context.Canceled)
					} else if result == wire.Result_ACCEPTED {
						require.NoError(t, got)
					} else {
						require.Error(t, got)
						require.NotErrorIs(t, got, context.Canceled)
						require.Equal(t, result == wire.Result_PERMANENT, consumererror.IsPermanent(got))
					}
					_, err = r.ReportResult(t.Context(), req)
					require.Equal(t, codes.NotFound, status.Code(err))
					require.Empty(t, r.active)
				}
			})
		})
	}
}

func TestExpiredWhileConsuming(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r := &rendezvous{active: make(map[string]*attempt)}
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		done := make(chan error, 1)
		go func() { done <- r.deliver(ctx, wire.Signal_METRICS, nil) }()
		synctest.Wait()
		resp, err := r.Pull(t.Context(), &wire.PullRequest{Signal: wire.Signal_METRICS})
		require.NoError(t, err)
		require.NotEmpty(t, resp.AttemptId)
		time.Sleep(time.Second)
		synctest.Wait()
		_, err = r.ReportResult(t.Context(), &wire.ReportResultRequest{AttemptId: resp.AttemptId, Result: wire.Result_ACCEPTED})
		require.Equal(t, codes.NotFound, status.Code(err))
		require.ErrorIs(t, <-done, context.DeadlineExceeded)
		require.Empty(t, r.active)
	})
}
