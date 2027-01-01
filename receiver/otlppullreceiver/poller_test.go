package otlppullreceiver

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/receiver/receivertest"
	"go.uber.org/multierr"
	"google.golang.org/grpc"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

type testClient struct {
	wire.OTLPPullServiceClient
	pull   func(context.Context) (*wire.PullResponse, error)
	report func(context.Context, *wire.ReportResultRequest) error
}

func (c testClient) Pull(ctx context.Context, _ *wire.PullRequest, _ ...grpc.CallOption) (*wire.PullResponse, error) {
	return c.pull(ctx)
}
func (c testClient) ReportResult(ctx context.Context, req *wire.ReportResultRequest, _ ...grpc.CallOption) (*wire.ReportResultResponse, error) {
	return nil, c.report(ctx, req)
}

func TestConsumerResults(t *testing.T) {
	retryable := errors.New("temporarily unavailable")
	permanent := consumererror.NewPermanent(errors.New("invalid data"))
	for _, tc := range []struct {
		name string
		err  error
		want wire.Result
	}{
		{"success", nil, wire.Result_ACCEPTED},
		{"retryable", retryable, wire.Result_RETRYABLE},
		{"permanent", permanent, wire.Result_PERMANENT},
		// Collector fan-out combines consumer errors with multierr.Append.
		{"two retryable errors", multierr.Append(retryable, errors.New("busy")), wire.Result_RETRYABLE},
		{"retryable then permanent", multierr.Append(retryable, permanent), wire.Result_PERMANENT},
		{"permanent then retryable", multierr.Append(permanent, retryable), wire.Result_PERMANENT},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const attemptID = "a"
			var consumed, reported int
			p := &poller{cfg: &Config{Timeout: time.Second}}
			p.consume = func(context.Context, []byte) error {
				consumed++
				return tc.err
			}
			client := testClient{
				pull: func(context.Context) (*wire.PullResponse, error) {
					return &wire.PullResponse{AttemptId: attemptID}, nil
				},
				report: func(_ context.Context, req *wire.ReportResultRequest) error {
					reported++
					require.Equal(t, attemptID, req.AttemptId)
					require.Equal(t, tc.want, req.Result)
					return nil
				},
			}
			found, err := p.once(t.Context(), client)
			require.NoError(t, err)
			require.True(t, found)
			require.Equal(t, 1, consumed)
			require.Equal(t, 1, reported)
		})
	}
}

func TestIndependentDeadlines(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := &poller{cfg: &Config{Timeout: time.Second}}
		var pull, consume context.Context
		lost := errors.New("lost reply")
		c := testClient{
			pull: func(ctx context.Context) (*wire.PullResponse, error) {
				pull = ctx
				time.Sleep(900 * time.Millisecond)
				return &wire.PullResponse{AttemptId: "a"}, nil
			},
			report: func(ctx context.Context, req *wire.ReportResultRequest) error {
				require.ErrorIs(t, consume.Err(), context.Canceled)
				require.Equal(t, wire.Result_ACCEPTED, req.Result)
				deadline, _ := ctx.Deadline()
				require.Equal(t, time.Second, time.Until(deadline))
				return lost
			},
		}
		p.consume = func(ctx context.Context, _ []byte) error {
			consume = ctx
			require.ErrorIs(t, pull.Err(), context.Canceled)
			time.Sleep(900 * time.Millisecond)
			return ctx.Err()
		}
		found, err := p.once(t.Context(), c)
		require.True(t, found)
		require.ErrorIs(t, err, lost)
	})
}

func TestShutdownDuringPoll(t *testing.T) {
	for _, stage := range []string{"pull", "consume", "report"} {
		t.Run(stage, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				p := &poller{cfg: &Config{Timeout: time.Minute}, cancel: cancel}
				wait := func(ctx context.Context) error {
					<-ctx.Done()
					if stage == "consume" {
						time.Sleep(time.Second)
					}
					return ctx.Err()
				}
				client := testClient{
					pull: func(ctx context.Context) (*wire.PullResponse, error) {
						if stage == "pull" {
							return nil, wait(ctx)
						}
						return &wire.PullResponse{AttemptId: "a"}, nil
					},
					report: func(ctx context.Context, _ *wire.ReportResultRequest) error {
						require.Equal(t, "report", stage)
						return wait(ctx)
					},
				}
				p.consume = func(ctx context.Context, _ []byte) error {
					if stage == "consume" {
						return wait(ctx)
					}
					return nil
				}
				p.wg.Go(func() { p.poll(ctx, "test", client) })
				synctest.Wait()
				stop, finish := context.WithTimeout(t.Context(), time.Millisecond)
				defer finish()
				err := p.Shutdown(stop)
				if stage == "consume" {
					require.ErrorIs(t, err, context.DeadlineExceeded)
				} else {
					require.NoError(t, err)
				}
				require.NoError(t, p.Shutdown(t.Context()))
			})
		})
	}
}

func TestShutdownDuringBackoff(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		p := &poller{cfg: &Config{PollInterval: time.Hour, Timeout: time.Second}, cancel: cancel}
		pulls := 0
		client := testClient{pull: func(context.Context) (*wire.PullResponse, error) {
			pulls++
			return &wire.PullResponse{}, nil
		}}
		p.wg.Go(func() { p.poll(ctx, "test", client) })
		synctest.Wait()
		before := time.Now()
		require.NoError(t, p.Shutdown(t.Context()))
		require.Equal(t, before, time.Now())
		require.Equal(t, 1, pulls)
	})
}

func TestPartialStart(t *testing.T) {
	cfg := defaultConfig().(*Config)
	cfg.Endpoints = []string{"127.0.0.1:1234", "dns://%zz"}
	cfg.TLS.Insecure = true
	p := &poller{cfg: cfg, set: receivertest.NewNopSettings(NewFactory().Type())}
	// Invalid URI fails synchronously during the second client creation.

	require.Error(t, p.Start(t.Context(), componenttest.NewNopHost()))
	require.NoError(t, p.Shutdown(t.Context()))
}
