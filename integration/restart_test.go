//go:build integration || (linux && isolation)

package integration

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
)

func TestThreeSignalsAndRestart(t *testing.T) {
	setup(t)
	source := node{
		collector: start(t, "source"),
		metrics:   net.JoinHostPort("127.0.0.1", os.Getenv("SOURCE_METRICS_PORT")),
	}
	sendMetric(t, "before_start")
	central := start(t, "central")
	central.wait(t, "before_start")
	source.waitFor(t, func(s sample) bool { return s.Sent == 1 && s.Queue == 0 && s.Failed == 0 })
	central.stop(t, false)
	retries := strings.Count(source.output(), "Will retry the request")
	sendMetric(t, "receiver_down")
	source.waitFor(t, func(s sample) bool {
		return s.Sent == 1 && s.Queue == 1 && s.Failed == 0 &&
			strings.Count(source.output(), "Will retry the request") > retries
	})
	central = start(t, "central")
	conn := connection(t, os.Getenv("INGRESS"))
	logs := plogotlp.NewExportRequest()
	logs.Logs().ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty().LogRecords().AppendEmpty().Body().SetStr("pull_log")
	traces := ptraceotlp.NewExportRequest()
	span := traces.Traces().ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans().AppendEmpty()
	span.SetName("pull_span")
	span.SetTraceID([16]byte{1})
	span.SetSpanID([8]byte{2})
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := plogotlp.NewGRPCClient(conn).Export(ctx, logs)
	require.NoError(t, err)
	_, err = ptraceotlp.NewGRPCClient(conn).Export(ctx, traces)
	require.NoError(t, err)
	sendMetric(t, "pull_metric")
	central.wait(t, "receiver_down", "pull_log", "pull_span", "pull_metric")
	source.waitFor(t, func(s sample) bool { return s.Sent == 5 && s.Queue == 0 && s.Failed == 0 })
	for _, id := range []string{"receiver_down", "pull_log", "pull_span", "pull_metric"} {
		require.Equal(t, 1, strings.Count(central.output(), id), id)
	}
	checkMetrics(t, "SOURCE_METRICS_PORT", "otelcol_exporter_sent_spans")
	checkMetrics(t, "CENTRAL_METRICS_PORT", "otelcol_receiver_accepted_log_records", "otelcol_receiver_accepted_metric_points")
}

func checkMetrics(t *testing.T, key string, names ...string) {
	t.Helper()
	client := http.Client{Timeout: time.Second}
	require.Eventually(t, func() bool {
		port, err := strconv.ParseUint(os.Getenv(key), 10, 16)
		if err != nil {
			return false
		}
		resp, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/metrics", port)) //nolint:gosec // G704: fixed loopback host, numeric test port
		if err != nil {
			return false
		}
		defer func() { require.NoError(t, resp.Body.Close()) }()
		data, err := io.ReadAll(resp.Body)
		if err != nil {
			return false
		}
		for _, name := range names {
			found := false
			for _, line := range strings.Split(string(data), "\n") {
				if !strings.HasPrefix(line, name) {
					continue
				}
				fields := strings.Fields(line)
				if len(fields) < 2 {
					continue
				}
				value, err := strconv.ParseFloat(fields[len(fields)-1], 64)
				if err == nil && value > 0 {
					found = true
					break
				}
			}
			if !found {
				return false
			}
		}
		return true
	}, 5*time.Second, 50*time.Millisecond)
}
