package otlppullexporter

import (
	"context"
	"errors"
	"io"
	"net"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
	"go.opentelemetry.io/collector/component/componenttest"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configstorage"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/exporter/exportertest"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestSharedServer(t *testing.T) {
	f := NewFactory()
	cfg := f.CreateDefaultConfig().(*Config)
	cfg.NetAddr.Endpoint = "127.0.0.1:0"
	host := componenttest.NewNopHost()
	ctx := t.Context()
	set := exportertest.NewNopSettings(f.Type())
	for _, order := range [][]int{{0, 1, 2}, {2, 0, 1}, {1, 2, 0}} {
		metrics, err := f.CreateMetrics(ctx, set, cfg)
		require.NoError(t, err)
		logs, err := f.CreateLogs(ctx, set, cfg)
		require.NoError(t, err)
		traces, err := f.CreateTraces(ctx, set, cfg)
		require.NoError(t, err)
		all := []*lifecycle{metrics.(*metricsExporter).lifecycle, logs.(*logsExporter).lifecycle, traces.(*tracesExporter).lifecycle}
		for _, i := range order {
			require.NoError(t, all[i].Start(ctx, host))
		}
		s := all[0].server
		for _, l := range all {
			require.Same(t, s, l.server)
		}
		require.NoError(t, all[order[1]].Shutdown(ctx))
		require.NoError(t, all[order[2]].Shutdown(ctx))
		live := all[order[0]]
		done := make(chan error, 1)
		go func() { done <- s.deliver(ctx, live.signal, []byte("remaining")) }()
		require.Eventually(t, func() bool { s.mu.Lock(); defer s.mu.Unlock(); return len(s.active) == 1 }, time.Second, time.Millisecond)
		resp, err := s.Pull(ctx, &wire.PullRequest{Signal: live.signal})
		require.NoError(t, err)
		require.NotEmpty(t, resp.AttemptId)
		_, err = s.ReportResult(ctx, &wire.ReportResultRequest{AttemptId: resp.AttemptId, Result: wire.Result_ACCEPTED})
		require.NoError(t, err)
		require.NoError(t, <-done)
		require.NoError(t, live.Shutdown(ctx))
		require.NoError(t, live.Shutdown(ctx))
		require.Empty(t, live.servers.running)
		listener, err := net.Listen("tcp", s.addr)
		require.NoError(t, err)
		require.NoError(t, listener.Close())
	}
}

type testHelper struct {
	component.StartFunc
	component.ShutdownFunc
}

func TestStartAndShutdownFailures(t *testing.T) {
	cfg := defaultConfig().(*Config)
	cfg.NetAddr.Endpoint = "127.0.0.1:0"
	f := &servers{running: make(map[*Config]*server)}
	ctx := t.Context()
	host := componenttest.NewNopHost()
	failure := errors.New("injected failure")
	create := func(signal wire.Signal, helper component.Component) *lifecycle {
		return &lifecycle{cfg: cfg, servers: f, signal: signal, helper: helper, set: exportertest.NewNopSettings(component.MustNewType("otlp_pull"))}
	}
	first := create(wire.Signal_METRICS, testHelper{ShutdownFunc: func(context.Context) error { return failure }})
	require.NoError(t, first.Start(ctx, host))
	second := create(wire.Signal_LOGS, testHelper{StartFunc: func(context.Context, component.Host) error { return failure }})
	require.ErrorIs(t, second.Start(ctx, host), failure)
	require.NoError(t, second.Shutdown(ctx))
	require.NoError(t, second.Shutdown(ctx))
	require.Len(t, first.server.signals, 1)
	other := *cfg
	other.NetAddr.Endpoint = first.server.addr
	third := create(wire.Signal_TRACES, testHelper{})
	third.cfg = &other
	require.Error(t, third.Start(ctx, host))
	require.NoError(t, third.Shutdown(ctx))
	require.ErrorIs(t, first.Shutdown(ctx), failure)
	require.Empty(t, f.running)
	failed := create(wire.Signal_LOGS, second.helper)
	require.ErrorIs(t, failed.Start(ctx, host), failure)
	require.NoError(t, failed.Shutdown(ctx))
	require.Empty(t, f.running)
}

type failingListener struct {
	err error
}

func (l failingListener) Accept() (net.Conn, error) { return nil, l.err }
func (failingListener) Close() error                { return nil }
func (failingListener) Addr() net.Addr              { return &net.TCPAddr{} }

type blockingStatusHost struct {
	component.Host
	entered chan struct{}
	release chan struct{}
	events  []*componentstatus.Event
}

func (h *blockingStatusHost) Report(event *componentstatus.Event) {
	h.events = append(h.events, event)
	if len(h.events) == 1 {
		close(h.entered)
	}
	<-h.release
}

func TestStartRollbackWaitsForFatalReport(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		ctx := t.Context()
		serveErr := errors.New("accept failed")
		startErr := errors.New("helper start failed")
		host := &blockingStatusHost{
			Host:    componenttest.NewNopHost(),
			entered: make(chan struct{}),
			release: make(chan struct{}),
		}
		release := sync.OnceFunc(func() { close(host.release) })
		defer release()

		// Preinstall the shared server so attach uses the test listener without
		// opening a socket. Start Serve inside the helper to control the ordering.
		cfg := defaultConfig().(*Config)
		s := &server{
			grpc:    grpc.NewServer(),
			signals: make(map[wire.Signal]bool),
			stopped: make(chan struct{}),
		}
		f := &servers{running: map[*Config]*server{cfg: s}}
		l := &lifecycle{
			servers: f,
			cfg:     cfg,
			signal:  wire.Signal_METRICS,
			set:     exportertest.NewNopSettings(component.MustNewType("otlp_pull")),
		}
		l.helper = testHelper{StartFunc: func(context.Context, component.Host) error {
			go s.serve(failingListener{err: serveErr}, host, l.set.Logger)
			select {
			case <-host.entered:
			case <-s.stopped:
			case <-host.release:
			}
			return startErr
		}}

		started := make(chan error, 1)
		go func() { started <- l.Start(ctx, host) }()
		synctest.Wait()
		require.Len(t, host.events, 1)
		require.Equal(t, componentstatus.StatusFatalError, host.events[0].Status())
		require.ErrorIs(t, host.events[0].Err(), serveErr)
		require.Empty(t, f.running)
		select {
		case <-s.stopped:
			t.Fatal("server stopped before the fatal report returned")
		case err := <-started:
			t.Fatalf("Start returned before the fatal report returned: %v", err)
		default:
		}

		release()
		require.ErrorIs(t, <-started, startErr)
		<-s.stopped
		require.Len(t, host.events, 1)
		require.NoError(t, l.Shutdown(ctx))
		require.NoError(t, l.Shutdown(ctx))
		require.Empty(t, f.running)
	})
}

func TestQueueCallbacks(t *testing.T) {
	for _, mode := range []string{"before_start", "missing_storage", "normal"} {
		t.Run(mode, func(t *testing.T) {
			telemetry := componenttest.NewTelemetry()
			t.Cleanup(func() { require.NoError(t, telemetry.Shutdown(context.Background())) })
			f := NewFactory()
			cfg := f.CreateDefaultConfig().(*Config)
			cfg.NetAddr.Endpoint = "127.0.0.1:0"
			cfg.Queue.Get().Batch = configoptional.Some(exporterhelper.NewDefaultBatchConfig())
			if mode == "missing_storage" {
				id := component.NewID(component.MustNewType("file_storage"))
				cfg.Queue.Get().StorageID = configoptional.Some(configstorage.ID(id))
			}
			set := exportertest.NewNopSettings(f.Type())
			set.TelemetrySettings = telemetry.NewTelemetrySettings()
			exp, err := f.CreateMetrics(t.Context(), set, cfg)
			require.NoError(t, err)
			metrics := []string{"otelcol_exporter_queue_size", "otelcol_exporter_queue_capacity"}
			for _, name := range metrics {
				_, err := telemetry.GetMetric(name)
				require.NoError(t, err)
			}
			if mode != "before_start" {
				err = exp.Start(t.Context(), componenttest.NewNopHost())
				if mode == "missing_storage" {
					require.Error(t, err)
				} else {
					require.NoError(t, err)
				}
			}
			require.NoError(t, exp.Shutdown(t.Context()))
			require.NoError(t, exp.Shutdown(t.Context()))
			require.Empty(t, exp.(*metricsExporter).servers.running)
			for _, name := range metrics {
				_, err := telemetry.GetMetric(name)
				require.Error(t, err, "%s still registered", name)
			}
		})
	}
}

func TestShutdownDuringHandshake(t *testing.T) {
	exp, addr, _ := startMetrics(t, func(*Config) {})
	conn, err := net.DialTimeout("tcp", addr, time.Second)
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })
	// The server sends its settings before waiting for the client preface.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	_, err = io.ReadFull(conn, make([]byte, 1))
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- exp.Shutdown(ctx) }()
	select {
	case err := <-done:
		require.NoError(t, err)
	case <-ctx.Done():
		require.NoError(t, conn.Close())
		t.Fatal("Shutdown waited for the peer to close")
	}
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(time.Second)))
	_, err = io.Copy(io.Discard, conn)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", addr)
	require.NoError(t, err)
	require.NoError(t, listener.Close())
}

func TestShutdownDeadline(t *testing.T) {
	f := NewFactory()
	cfg := f.CreateDefaultConfig().(*Config)
	cfg.NetAddr.Endpoint = "127.0.0.1:0"
	exp, err := f.CreateMetrics(t.Context(), exportertest.NewNopSettings(f.Type()), cfg)
	require.NoError(t, err)
	require.NoError(t, exp.Start(t.Context(), componenttest.NewNopHost()))
	ctx, cancel := context.WithDeadline(t.Context(), time.Now().Add(-time.Second))
	defer cancel()
	require.ErrorIs(t, exp.Shutdown(ctx), context.DeadlineExceeded)
	require.Empty(t, exp.(*metricsExporter).servers.running)
	require.ErrorIs(t, exp.Shutdown(t.Context()), context.DeadlineExceeded)
}

func TestNoQueueLimit(t *testing.T) {
	exp, _, client := startMetrics(t, func(cfg *Config) {
		cfg.Queue = configoptional.None[exporterhelper.QueueBatchConfig]()
		cfg.Retry.Enabled = false
		cfg.Timeout = time.Minute
	})
	l := exp.(*metricsExporter).lifecycle
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, maxInFlight)
	for range maxInFlight {
		go func() { done <- exp.ConsumeMetrics(ctx, metric("active")) }()
	}
	require.Eventually(t, func() bool { return l.inFlight.Load() == maxInFlight }, time.Second, time.Millisecond)
	err := exp.ConsumeMetrics(ctx, metric("overflow"))
	require.ErrorContains(t, err, "too many active")
	require.False(t, consumererror.IsPermanent(err))
	cancel()
	for range maxInFlight {
		require.ErrorIs(t, <-done, context.Canceled)
	}
	require.Zero(t, l.inFlight.Load())
	require.Empty(t, l.server.active)
	go func() { done <- exp.ConsumeMetrics(t.Context(), metric("recovered")) }()
	resp := pull(t, client)
	require.Equal(t, codes.OK, report(t, client, resp.AttemptId, wire.Result_ACCEPTED))
	require.NoError(t, <-done)
}

func BenchmarkPayloadLimit(b *testing.B) {
	md := metric("size")
	md.ResourceMetrics().At(0).Resource().Attributes().PutEmptyBytes("data").FromRaw(make([]byte, 2*wire.MaxPayload))
	req := pmetricotlp.NewExportRequestFromMetrics(md)
	l := &lifecycle{stopping: context.Background()}
	b.Run("marshal_first", func(b *testing.B) {
		for b.Loop() {
			if !req.ValidateUTF8() {
				b.Fatal("invalid")
			}
			payload, err := req.MarshalProto()
			if err != nil || len(payload) <= wire.MaxPayload {
				b.Fatal("unexpected payload")
			}
		}
	})
	b.Run("size_first", func(b *testing.B) {
		for b.Loop() {
			if !errors.Is(l.push(b.Context(), req, (&pmetric.ProtoMarshaler{}).MetricsSize(md)), oversizedPayload) {
				b.Fatal("expected rejection")
			}
		}
	})
}
