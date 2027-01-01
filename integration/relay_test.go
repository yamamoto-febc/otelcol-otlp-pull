//go:build integration || experiment

package integration

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/stats"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

// Both transports traverse one test relay. Count gRPC message bytes on
// the initiating side only, including the 5-byte prefix in each direction.
type link struct {
	wire.UnimplementedOTLPPullServiceServer
	mu                                              sync.Mutex
	attempts                                        map[string]bool
	duplicates, empty, pulls, reports, active, peak int
	bytes                                           atomic.Int64
}

func (l *link) TagRPC(ctx context.Context, _ *stats.RPCTagInfo) context.Context   { return ctx }
func (l *link) TagConn(ctx context.Context, _ *stats.ConnTagInfo) context.Context { return ctx }
func (l *link) HandleConn(context.Context, stats.ConnStats)                       {}
func (l *link) HandleRPC(_ context.Context, s stats.RPCStats) {
	switch p := s.(type) {
	case *stats.InPayload:
		l.bytes.Add(int64(p.WireLength))
	case *stats.OutPayload:
		l.bytes.Add(int64(p.WireLength))
	}
}

func (l *link) waitForReports(t *testing.T, total int) {
	t.Helper()
	// Source can record success before the relay receives the RPC response.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		l.mu.Lock()
		defer l.mu.Unlock()
		assert.Equal(c, total, l.reports)
	}, 5*time.Second, 10*time.Millisecond)
}

func (l *link) relay(t *testing.T, target string, delay time.Duration) string {
	t.Helper()
	conn := connection(t, target)
	forward := func(ctx context.Context, req any, info *grpc.UnaryServerInfo, _ grpc.UnaryHandler) (any, error) {
		if delay > 0 {
			time.Sleep(delay)
		}
		var resp any
		switch req.(type) {
		case *wire.PullRequest:
			resp = &wire.PullResponse{}
		case *wire.ReportResultRequest:
			resp = &wire.ReportResultResponse{}
		default:
			resp = &emptypb.Empty{}
		}
		if err := conn.Invoke(ctx, info.FullMethod, req, resp); err != nil {
			return nil, err
		}
		l.mu.Lock()
		defer l.mu.Unlock()
		switch r := resp.(type) {
		case *wire.PullResponse:
			l.pulls++
			if r.AttemptId == "" {
				l.empty++
			} else {
				if _, seen := l.attempts[r.AttemptId]; seen {
					l.duplicates++
				}
				l.attempts[r.AttemptId] = true
				l.active++
				l.peak = max(l.peak, l.active)
			}
		case *wire.ReportResultResponse:
			id := req.(*wire.ReportResultRequest).AttemptId
			if !l.attempts[id] {
				return nil, status.Error(codes.Internal, "report without an active claim")
			}
			l.attempts[id] = false
			l.reports++
			l.active--
		}
		return resp, nil
	}
	server := grpc.NewServer(grpc.UnaryInterceptor(forward), grpc.StatsHandler(l))
	wire.RegisterOTLPPullServiceServer(server, l)
	pmetricotlp.RegisterGRPCServer(server, &pmetricotlp.UnimplementedGRPCServer{})
	plogotlp.RegisterGRPCServer(server, &plogotlp.UnimplementedGRPCServer{})
	ptraceotlp.RegisterGRPCServer(server, &ptraceotlp.UnimplementedGRPCServer{})
	return listen(t, server)
}
