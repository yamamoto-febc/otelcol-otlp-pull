//go:build integration

package integration

import (
	"bytes"
	"context"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

// The relay records claims and completed reports in memory. A fault can
// suspend an RPC until the receiver stops or discard a response.
type boundary struct {
	wire.UnimplementedOTLPPullServiceServer
	source    wire.OTLPPullServiceClient
	point     string
	reached   chan struct{}
	claimed   chan *wire.PullResponse
	reported  chan *wire.ReportResultRequest
	committed atomic.Bool
	nextPull  chan *wire.PullResponse
}

func newBoundary(t *testing.T, source, point string) (*boundary, string) {
	t.Helper()
	b := &boundary{
		source:   wire.NewOTLPPullServiceClient(connection(t, source)),
		point:    point,
		reached:  make(chan struct{}, 1),
		claimed:  make(chan *wire.PullResponse, 8),
		reported: make(chan *wire.ReportResultRequest, 8),
		nextPull: make(chan *wire.PullResponse, 1),
	}
	server := grpc.NewServer()
	wire.RegisterOTLPPullServiceServer(server, b)
	return b, listen(t, server)
}

func take[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case item := <-ch:
		return item
	case <-time.After(10 * time.Second):
		t.Fatal("timed out waiting for an RPC event")
		var zero T
		return zero
	}
}

func (b *boundary) completed(t *testing.T, claim *wire.PullResponse) {
	t.Helper()
	report := take(t, b.reported)
	require.Equal(t, claim.AttemptId, report.AttemptId, "result must refer to the claimed attempt")
	require.Equal(t, wire.Result_ACCEPTED, report.Result)
}

func (b *boundary) Pull(ctx context.Context, req *wire.PullRequest) (*wire.PullResponse, error) {
	resp, err := b.source.Pull(ctx, req)
	if err == nil && req.Signal == wire.Signal_METRICS && b.committed.Load() {
		select {
		case b.nextPull <- resp:
		default:
		}
	}
	if err != nil || resp.AttemptId == "" {
		return resp, err
	}
	select {
	case b.claimed <- resp:
	default:
		return nil, status.Error(codes.ResourceExhausted, "unexpected number of claims")
	}
	if b.point == "before_consume" {
		select {
		case b.reached <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if b.point == "lost_pull" {
		return nil, status.Error(codes.Unavailable, "injected Pull response loss")
	}
	return resp, err
}

func (b *boundary) ReportResult(ctx context.Context, req *wire.ReportResultRequest) (*wire.ReportResultResponse, error) {
	if b.point == "after_consume" {
		select {
		case b.reached <- struct{}{}:
		default:
		}
		<-ctx.Done()
		return nil, ctx.Err()
	}
	resp, err := b.source.ReportResult(ctx, req)
	if err == nil {
		select {
		case b.reported <- req:
		default:
			return nil, status.Error(codes.ResourceExhausted, "unexpected number of reports")
		}
	}
	if err == nil && b.point == "lost_reply" {
		b.committed.Store(true)
		select {
		case b.reached <- struct{}{}:
		default:
		}
		return nil, status.Error(codes.Unavailable, "injected loss after completion")
	}
	return resp, err
}

func TestReceiverFaults(t *testing.T) {
	for _, tc := range []struct {
		name, point string
		kill        bool
	}{
		{"before_consume", "before_consume", true},
		{"after_consume", "after_consume", true},
		{"graceful_before_consume", "before_consume", false},
		{"graceful_after_consume", "after_consume", false},
		{"lost_pull", "lost_pull", false},
		{"lost_reply", "lost_reply", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			setup(t)
			start(t, "source")
			sendMetric(t, "fault_metric")
			source := os.Getenv("SOURCE")
			relay, endpoint := newBoundary(t, source, tc.point)
			t.Setenv("SOURCE", endpoint)
			central := start(t, "central")
			original := take(t, relay.claimed)
			if tc.point == "lost_pull" {
				central.wait(t, "injected Pull response loss")
			} else {
				take(t, relay.reached)
			}
			if tc.point == "before_consume" || tc.point == "lost_pull" {
				require.NotContains(t, central.output(), "fault_metric", "consumer ran before the injected failure")
			} else {
				central.wait(t, "fault_metric")
			}
			if tc.point == "lost_reply" {
				relay.completed(t, original)
				central.wait(t, "injected loss after completion")
				resp := take(t, relay.nextPull)
				require.Empty(t, resp.AttemptId, "unexpected claim after completion")
				require.Empty(t, resp.Payload)
				require.Equal(t, 1, strings.Count(central.output(), "fault_metric"))
				return
			}
			// Stop the original receiver before the peer can claim a retry.
			observer, peerEndpoint := newBoundary(t, source, "")
			t.Setenv("SOURCE", peerEndpoint)
			_, port, err := net.SplitHostPort(address(t))
			require.NoError(t, err)
			t.Setenv("CENTRAL_METRICS_PORT", port)
			central.stop(t, tc.kill)
			peer := start(t, "central")
			sendMetric(t, "peer_progress")
			peer.wait(t, "peer_progress")
			peer.wait(t, "fault_metric")
			require.Equal(t, 1, strings.Count(peer.output(), "fault_metric"))
			require.Equal(t, 1, strings.Count(peer.output(), "peer_progress"))
			// The peer can claim the retry and new input in either order.
			var retry *wire.PullResponse
			for range 2 {
				claim := take(t, observer.claimed)
				observer.completed(t, claim)
				if bytes.Equal(claim.Payload, original.Payload) {
					retry = claim
				}
			}
			require.NotNil(t, retry, "the peer must claim the original payload again")
			require.NotEqual(t, retry.AttemptId, original.AttemptId, "retry must use a new attempt ID")
			require.Empty(t, observer.claimed)
			require.Empty(t, observer.reported)
			_, err = relay.source.ReportResult(t.Context(), &wire.ReportResultRequest{AttemptId: original.AttemptId, Result: wire.Result_ACCEPTED})
			require.Equal(t, codes.NotFound, status.Code(err))
			total := strings.Count(central.output(), "fault_metric") + strings.Count(peer.output(), "fault_metric")
			if tc.point == "after_consume" {
				require.Equal(t, 2, total)
			} else {
				require.Equal(t, 1, total)
			}
		})
	}
}

// A slow consumer can succeed after another receiver accepts the retry.
// Count downstream receipts to detect duplicates.
func TestSlowConsumer(t *testing.T) {
	setup(t)
	ingress, endpoint := address(t), address(t)
	source := launch(t, true, otlpInput(ingress), pullOutput(endpoint, 2, 500*time.Millisecond), "metrics")
	l := &ledger{items: make(map[string][]receipt)}
	started := make(chan struct{})
	release := make(chan struct{})
	var first atomic.Bool
	server := grpc.NewServer()
	pmetricotlp.RegisterGRPCServer(server, &metricSink{accept: func(id string) {
		if first.CompareAndSwap(false, true) {
			close(started)
			select {
			case <-release:
			case <-time.After(5 * time.Second):
			}
		}
		l.record(id, 0)
	}})
	firstRelay, firstEndpoint := newBoundary(t, endpoint, "")
	slow := launch(t, false, pullInput([]string{firstEndpoint}, 10*time.Millisecond), otlpOutput(listen(t, server)), "metrics")
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	require.NoError(t, sendPoint(ctx, pmetricotlp.NewGRPCClient(connection(t, ingress)), 42, ""))
	select {
	case <-started:
	case <-ctx.Done():
		t.Fatal("consumer did not start")
	}
	original := take(t, firstRelay.claimed)
	peer, peerEndpoint := newBoundary(t, endpoint, "")
	launch(t, false, pullInput([]string{peerEndpoint}, 10*time.Millisecond), otlpOutput(l.sink(t, 1)), "metrics")
	retry := take(t, peer.claimed)
	require.NotEqual(t, original.AttemptId, retry.AttemptId, "retry must use a new attempt ID")
	require.True(t, bytes.Equal(original.Payload, retry.Payload), "retry must carry the same data")
	peer.completed(t, retry)
	source.waitFor(t, func(s sample) bool { return s.Sent == 1 })
	require.Equal(t, 1, l.count())
	close(release)
	slow.wait(t, "attempt unavailable")
	l.mu.Lock()
	defer l.mu.Unlock()
	require.Len(t, l.items["m42"], 2)
	require.Equal(t, 1, l.items["m42"][0].receiver)
	require.Equal(t, 0, l.items["m42"][1].receiver)
}
