//go:build integration || outage || experiment || (linux && isolation)

package integration

import (
	"context"
	"fmt"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	"google.golang.org/grpc"
)

// Give each Central its own OTLP listener to identify which receiver got each item.
type ledger struct {
	mu    sync.Mutex
	items map[string][]receipt
}

type receipt struct {
	receiver int
	at       time.Time
}

func (l *ledger) record(id string, receiver int) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.items[id] = append(l.items[id], receipt{receiver, time.Now()})
}

func (l *ledger) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.items)
}

type metricSink struct {
	pmetricotlp.UnimplementedGRPCServer
	accept func(string)
}

func (s *metricSink) Export(_ context.Context, req pmetricotlp.ExportRequest) (pmetricotlp.ExportResponse, error) {
	for _, r := range req.Metrics().ResourceMetrics().All() {
		for _, scope := range r.ScopeMetrics().All() {
			for _, m := range scope.Metrics().All() {
				for _, point := range m.Gauge().DataPoints().All() {
					s.accept(fmt.Sprintf("m%d", point.IntValue()))
				}
			}
		}
	}
	return pmetricotlp.NewExportResponse(), nil
}

type logSink struct {
	plogotlp.UnimplementedGRPCServer
	accept func(string)
}

func (s *logSink) Export(_ context.Context, req plogotlp.ExportRequest) (plogotlp.ExportResponse, error) {
	for _, r := range req.Logs().ResourceLogs().All() {
		for _, scope := range r.ScopeLogs().All() {
			for _, item := range scope.LogRecords().All() {
				s.accept(item.Body().Str())
			}
		}
	}
	return plogotlp.NewExportResponse(), nil
}

type traceSink struct {
	ptraceotlp.UnimplementedGRPCServer
	accept func(string)
}

func (s *traceSink) Export(_ context.Context, req ptraceotlp.ExportRequest) (ptraceotlp.ExportResponse, error) {
	for _, r := range req.Traces().ResourceSpans().All() {
		for _, scope := range r.ScopeSpans().All() {
			for _, item := range scope.Spans().All() {
				s.accept(item.Name())
			}
		}
	}
	return ptraceotlp.NewExportResponse(), nil
}

func listen(t *testing.T, server *grpc.Server) string {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	go func() {
		if err := server.Serve(l); err != nil {
			t.Error(err)
		}
	}()
	t.Cleanup(server.Stop)
	return l.Addr().String()
}

func (l *ledger) sink(t *testing.T, receiver int) string {
	t.Helper()
	s := grpc.NewServer()
	accept := func(id string) { l.record(id, receiver) }
	pmetricotlp.RegisterGRPCServer(s, &metricSink{accept: accept})
	plogotlp.RegisterGRPCServer(s, &logSink{accept: accept})
	ptraceotlp.RegisterGRPCServer(s, &traceSink{accept: accept})
	return listen(t, s)
}

type node struct {
	*collector
	metrics string
}

func launch(t *testing.T, source bool, receiver, exporter, signals string) node {
	t.Helper()
	binary := os.Getenv("OTLP_PULL_COLLECTOR")
	if source && os.Getenv("OTLP_PULL_SOURCE_BINARY") != "" {
		binary = os.Getenv("OTLP_PULL_SOURCE_BINARY")
	}
	metrics := address(t)
	_, port, err := net.SplitHostPort(metrics)
	require.NoError(t, err)
	config := fmt.Sprintf(`receivers:
  %s
exporters:
  %s
service:
  telemetry:
    metrics:
      level: normal
      readers:
        - pull:
            exporter:
              prometheus:
                host: 127.0.0.1
                port: %s
  pipelines:
`, receiver, exporter, port)
	if strings.Contains(exporter, "storage: file_storage") {
		config = strings.Replace(config, "service:\n", "service:\n  extensions: [file_storage]\n", 1)
		if strings.Contains(exporter, "max_size:") {
			config = strings.Replace(config, "  telemetry:\n", "  telemetry:\n    logs: {level: debug}\n", 1)
		}
	}
	for _, signal := range strings.Fields(signals) {
		config += fmt.Sprintf("    %s: {receivers: [%s], exporters: [%s]}\n", signal, strings.Split(receiver, ":")[0], strings.Split(exporter, ":")[0])
	}
	dir := t.TempDir()
	if source && os.Getenv("OTLP_PULL_ISOLATED") == "1" {
		// The isolated UID needs read access to this synthetic config only.
		dir = "."
	}
	f, err := os.CreateTemp(dir, "node-*.yaml")
	require.NoError(t, err)
	path := f.Name()
	t.Cleanup(func() { require.NoError(t, os.Remove(path)) })
	_, err = f.WriteString(config)
	require.NoError(t, err)
	if dir == "." {
		require.NoError(t, f.Chmod(0644))
	}
	require.NoError(t, f.Close())
	return node{startConfig(t, binary, path), metrics}
}

func otlpInput(endpoint string) string {
	return fmt.Sprintf("otlp: {protocols: {grpc: {endpoint: %s}}}", endpoint)
}

func otlpOutput(endpoint string) string {
	return fmt.Sprintf("otlp_grpc: {endpoint: %s, tls: {insecure: true}, compression: none, sending_queue: {wait_for_result: true}, retry_on_failure: {enabled: false}}", endpoint)
}

func pullInput(endpoints []string, interval time.Duration) string {
	return fmt.Sprintf("otlp_pull: {endpoints: [%s], tls: {insecure: true}, poll_interval: %s}", strings.Join(endpoints, ", "), interval)
}

func pullOutput(endpoint string, workers int, timeout time.Duration) string {
	return fmt.Sprintf("otlp_pull: {endpoint: %s, timeout: %s, sending_queue: {sizer: requests, queue_size: 4096, num_consumers: %d}, retry_on_failure: {initial_interval: 100ms, max_interval: 1s, max_elapsed_time: 0s}}", endpoint, timeout, workers)
}

func sendPoint(ctx context.Context, client pmetricotlp.GRPCClient, id int, padding string) error {
	req := pmetricotlp.NewExportRequest()
	m := req.Metrics().ResourceMetrics().AppendEmpty().ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
	m.SetName("synthetic")
	point := m.SetEmptyGauge().DataPoints().AppendEmpty()
	point.SetIntValue(int64(id))
	if padding != "" {
		point.Attributes().PutStr("padding", padding)
	}
	_, err := client.Export(ctx, req, grpc.WaitForReady(true))
	return err
}
