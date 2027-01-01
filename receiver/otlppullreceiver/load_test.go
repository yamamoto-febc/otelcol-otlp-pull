//go:build load && unix

package otlppullreceiver

import (
	"context"
	"fmt"
	"net"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/receiver/receivertest"
	"go.uber.org/zap"
	"go.uber.org/zap/zapcore"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

type loadServer struct {
	wire.UnimplementedOTLPPullServiceServer
	pulls, reports, connections atomic.Int64
	ready                       atomic.Bool
	first                       atomic.Int64
}

func (s *loadServer) Pull(context.Context, *wire.PullRequest) (*wire.PullResponse, error) {
	s.pulls.Add(1)
	if !s.ready.Load() {
		return &wire.PullResponse{}, nil
	}
	s.first.CompareAndSwap(0, time.Now().UnixNano())
	return &wire.PullResponse{AttemptId: "test", Payload: []byte{1}}, nil
}
func (s *loadServer) ReportResult(context.Context, *wire.ReportResultRequest) (*wire.ReportResultResponse, error) {
	s.reports.Add(1)
	return &wire.ReportResultResponse{}, nil
}

type countedListener struct {
	net.Listener
	count *atomic.Int64
}

func (l countedListener) Accept() (net.Conn, error) {
	c, err := l.Listener.Accept()
	if err == nil {
		l.count.Add(1)
	}
	return c, err
}

func cpuTime(t *testing.T) time.Duration {
	t.Helper()
	var usage syscall.Rusage
	require.NoError(t, syscall.Getrusage(syscall.RUSAGE_SELF, &usage))
	return time.Duration(usage.Utime.Nano() + usage.Stime.Nano())
}

// One process, distinct loopback listeners and three real pollers.
// The fake service measures transport overhead without decoding pdata.
func TestPollingLoad(t *testing.T) {
	for _, n := range []int{1, 10, 64} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			service := &loadServer{}
			cfg := defaultConfig().(*Config)
			cfg.TLS.Insecure = true
			cfg.PollInterval = 200 * time.Millisecond
			server := grpc.NewServer()
			wire.RegisterOTLPPullServiceServer(server, service)
			t.Cleanup(server.Stop)
			for range n {
				l, err := net.Listen("tcp", "127.0.0.1:0")
				require.NoError(t, err)
				cfg.Endpoints = append(cfg.Endpoints, l.Addr().String())
				go func() {
					if err := server.Serve(countedListener{l, &service.connections}); err != nil {
						t.Error(err)
					}
				}()
			}
			core, logs := observer.New(zapcore.WarnLevel)
			set := receivertest.NewNopSettings(NewFactory().Type())
			set.Logger = zap.New(core)
			for _, signal := range []wire.Signal{wire.Signal_METRICS, wire.Signal_LOGS, wire.Signal_TRACES} {
				p := &poller{cfg: cfg, set: set, signal: signal, consume: func(context.Context, []byte) error { return nil }}
				require.NoError(t, p.Start(t.Context(), componenttest.NewNopHost()))
				t.Cleanup(func() { require.NoError(t, p.Shutdown(context.Background())) })
			}
			require.Eventually(t, func() bool { return service.connections.Load() == int64(3*n) }, 5*time.Second, 10*time.Millisecond)
			time.Sleep(300 * time.Millisecond)
			start := time.Now()
			cpu := cpuTime(t)
			initial := service.pulls.Load()
			time.Sleep(2 * time.Second)
			idle := service.pulls.Load() - initial
			t.Logf("connections=%d empty_pulls/s=%.1f cpu_ms/s=%.2f", service.connections.Load(), float64(idle)/time.Since(start).Seconds(), float64(cpuTime(t)-cpu)/1e6/time.Since(start).Seconds())
			start = time.Now()
			service.ready.Store(true)
			time.Sleep(time.Second)
			t.Logf("first_pull=%s reports/s=%.0f", time.Unix(0, service.first.Load()).Sub(start), float64(service.reports.Load())/time.Since(start).Seconds())
			require.Positive(t, service.reports.Load())
			server.Stop()
			time.Sleep(time.Second)
			t.Logf("offline_warnings/s=%d", logs.Len())
			require.LessOrEqual(t, logs.Len(), 3*n)
			restarted := grpc.NewServer()
			t.Cleanup(restarted.Stop)
			wire.RegisterOTLPPullServiceServer(restarted, service)
			for _, addr := range cfg.Endpoints {
				l, err := net.Listen("tcp", addr)
				require.NoError(t, err)
				go func() {
					if err := restarted.Serve(l); err != nil {
						t.Error(err)
					}
				}()
			}
			before := service.reports.Load()
			require.Eventually(t, func() bool { return service.reports.Load() > before }, 10*time.Second, 10*time.Millisecond)
		})
	}
}
