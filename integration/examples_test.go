//go:build integration

package integration

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestMultiEndpoint(t *testing.T) {
	setup(t)
	t.Setenv("SECOND_SOURCE", address(t))
	start(t, "source")
	central := start(t, "multi")
	sendMetric(t, "source_one")
	central.wait(t, "source_one")
	t.Setenv("SOURCE", os.Getenv("SECOND_SOURCE"))
	t.Setenv("INGRESS", address(t))
	_, port, err := net.SplitHostPort(address(t))
	require.NoError(t, err)
	t.Setenv("SOURCE_METRICS_PORT", port)
	start(t, "source")
	sendMetric(t, "source_two")
	central.wait(t, "source_two")
}

const persistentShutdownAttemptTimeout = 30 * time.Second

func persistentShutdownConfig(t *testing.T) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "examples", "persistent.yaml"))
	require.NoError(t, err)
	config := string(data)
	const queue = "      storage: file_storage\n"
	const disabled = "      level: none\n"
	const timeout = "    timeout: 3s\n"
	require.Equal(t, 1, strings.Count(config, queue))
	require.Equal(t, 1, strings.Count(config, disabled))
	require.Equal(t, 1, strings.Count(config, timeout))
	config = strings.Replace(config, queue, queue+"      sizer: requests\n", 1)
	config = strings.Replace(config, timeout, "    timeout: "+persistentShutdownAttemptTimeout.String()+"\n", 1)
	config = strings.Replace(config, disabled, `      level: normal
      readers:
        - pull:
            exporter:
              prometheus:
                host: 127.0.0.1
                port: ${env:SOURCE_METRICS_PORT}
`, 1)
	file, err := os.CreateTemp(t.TempDir(), "persistent-*.yaml")
	require.NoError(t, err)
	defer func() { require.NoError(t, file.Close()) }()
	_, err = io.WriteString(file, config)
	require.NoError(t, err)
	return file.Name()
}

func checkRecoveredQueue(t *testing.T, source node, dispatched int) {
	t.Helper()
	// Only the metrics queue received a request. Startup loads its metadata before workers start.
	output := source.output()
	const marker = "Loaded queue metadata\t"
	require.Equal(t, 1, strings.Count(output, marker), output)
	_, fields, _ := strings.Cut(output, marker)
	fields, _, _ = strings.Cut(fields, "\n")
	var metadata struct {
		ReadIndex       int  `json:"readIndex"`
		WriteIndex      int  `json:"writeIndex"`
		DispatchedItems *int `json:"dispatchedItems"`
	}
	require.NoError(t, json.Unmarshal([]byte(fields), &metadata), output)
	require.Equal(t, 1, metadata.ReadIndex, output)
	require.Equal(t, 1, metadata.WriteIndex, output)
	require.NotNil(t, metadata.DispatchedItems, output)
	require.Equal(t, dispatched, *metadata.DispatchedItems, output)
	require.NotContains(t, output, "Failed getting metadata", output)
	require.NotContains(t, output, "Failed retrieving item", output)
	require.NotContains(t, output, "Failed unmarshalling item", output)
	require.NotContains(t, output, "Errors occurred while moving items for dispatching back to queue", output)
}

func claimedMetricName(t *testing.T, resp *wire.PullResponse) string {
	t.Helper()
	md := pmetricotlp.NewExportRequest()
	require.NoError(t, md.UnmarshalProto(resp.Payload))
	require.Equal(t, 1, md.Metrics().DataPointCount())
	resources := md.Metrics().ResourceMetrics()
	require.Equal(t, 1, resources.Len())
	scopes := resources.At(0).ScopeMetrics()
	require.Equal(t, 1, scopes.Len())
	metrics := scopes.At(0).Metrics()
	require.Equal(t, 1, metrics.Len())
	return metrics.At(0).Name()
}

func TestPersistentShutdown(t *testing.T) {
	for _, retry := range []bool{true, false} {
		t.Run(fmt.Sprintf("retry_%t", retry), func(t *testing.T) {
			setup(t)
			t.Setenv("RETRY_ENABLED", strconv.FormatBool(retry))
			path := persistentShutdownConfig(t)
			startSource := func() node {
				return node{
					collector: startConfig(t, collectorBinary("persistent"), path),
					metrics:   net.JoinHostPort("127.0.0.1", os.Getenv("SOURCE_METRICS_PORT")),
				}
			}
			source := startSource()
			started := time.Now()
			sendMetric(t, "shutdown_metric")
			client := wire.NewOTLPPullServiceClient(connection(t, os.Getenv("SOURCE")))
			beforeCtx, cancelBefore := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancelBefore()
			req := &wire.PullRequest{Signal: wire.Signal_METRICS}
			var before *wire.PullResponse
			for {
				var err error
				before, err = client.Pull(beforeCtx, req, grpc.WaitForReady(true))
				require.NoError(t, err)
				if before.AttemptId != "" {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
			require.Equal(t, "shutdown_metric", claimedMetricName(t, before))
			initial := source.sample(t)
			require.Positive(t, initial.queueSeries, source.output())
			require.Equal(t, int64(1), initial.Queue, source.output())
			require.Zero(t, initial.Sent, source.output())
			require.Zero(t, initial.Failed, source.output())
			source.stop(t, false)
			// With retries disabled, an expired attempt can leave the same metadata as shutdown cancellation.
			require.Less(t, time.Since(started), persistentShutdownAttemptTimeout,
				"the original attempt must still be within its timeout when the Collector exits")

			source = startSource()
			want := map[string]int{"probe": 1}
			if retry {
				want["shutdown_metric"] = 1
			}
			recovered := len(want) - 1
			checkRecoveredQueue(t, source, recovered)
			// A dispatched request counts toward queue size even before Pull can claim it.
			// Check the first sample so a timeout cannot hide an unexpected recovery.
			startup := source.sample(t)
			require.Equal(t, initial.queueSeries, startup.queueSeries, source.output())
			require.Equal(t, int64(recovered), startup.Queue, source.output())
			require.Zero(t, startup.Sent, source.output())
			require.Zero(t, startup.Failed, source.output())

			sendMetric(t, "probe")
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			seen := map[string]int{}
			attempts := map[string]bool{before.AttemptId: true}
			for len(seen) < len(want) {
				resp, err := client.Pull(ctx, req, grpc.WaitForReady(true))
				require.NoError(t, err)
				if resp.AttemptId == "" {
					time.Sleep(10 * time.Millisecond)
					continue
				}
				require.False(t, attempts[resp.AttemptId], "restart must issue distinct new attempt IDs")
				attempts[resp.AttemptId] = true
				name := claimedMetricName(t, resp)
				require.Contains(t, want, name, "unexpected metric after restart")
				require.Zero(t, seen[name], "duplicate metric %s", name)
				seen[name]++
				_, err = client.ReportResult(ctx, &wire.ReportResultRequest{AttemptId: resp.AttemptId, Result: wire.Result_ACCEPTED})
				require.NoError(t, err)
			}
			// ReportResult can return before the exporter records success and releases the request.
			source.waitFor(t, func(s sample) bool {
				return s.queueSeries == initial.queueSeries && s.Queue == 0 &&
					s.Sent == int64(len(want)) && s.Failed == 0
			})
			require.Equal(t, want, seen)
			finalCtx, cancelFinal := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancelFinal()
			resp, err := client.Pull(finalCtx, req)
			require.NoError(t, err)
			require.Empty(t, resp.AttemptId, "unexpected claim after recovery")
		})
	}
}

func TestPersistentKill(t *testing.T) {
	setup(t)
	source := start(t, "persistent")
	sendMetric(t, "in_flight")
	client := wire.NewOTLPPullServiceClient(connection(t, os.Getenv("SOURCE")))
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	pull := func() *wire.PullResponse {
		for {
			resp, err := client.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_METRICS}, grpc.WaitForReady(true))
			require.NoError(t, err)
			if resp.AttemptId != "" {
				return resp
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	before := pull()
	sendMetric(t, "also_queued")
	source.stop(t, true)
	start(t, "persistent")
	// Recovery appends in-flight items. Concurrent consumers can reorder them.
	first, second := pull(), pull()
	require.True(t, before.AttemptId != first.AttemptId && before.AttemptId != second.AttemptId, "restart reused the previous attempt ID")
	require.NotEqual(t, first.AttemptId, second.AttemptId, "recovered requests must have distinct attempt IDs")
	require.True(t, bytes.Equal(before.Payload, first.Payload) || bytes.Equal(before.Payload, second.Payload))
	var names []string
	for _, item := range []*wire.PullResponse{first, second} {
		req := pmetricotlp.NewExportRequest()
		require.NoError(t, req.UnmarshalProto(item.Payload))
		names = append(names, req.Metrics().ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0).Name())
	}
	require.ElementsMatch(t, []string{"in_flight", "also_queued"}, names)
	_, err := client.ReportResult(ctx, &wire.ReportResultRequest{AttemptId: before.AttemptId, Result: wire.Result_ACCEPTED})
	require.Equal(t, codes.NotFound, status.Code(err))
	// Leave both attempts unreported. The real receiver must recover both.
	central := start(t, "central")
	central.wait(t, "in_flight", "also_queued")
	require.Equal(t, 1, strings.Count(central.output(), "in_flight"))
	require.Equal(t, 1, strings.Count(central.output(), "also_queued"))
}

func TestBatch(t *testing.T) {
	setup(t)
	start(t, "batched")
	sendMetric(t, "batch_first")
	sendMetric(t, "batch_second")
	client := wire.NewOTLPPullServiceClient(connection(t, os.Getenv("SOURCE")))
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for {
		resp, err := client.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_METRICS})
		require.NoError(t, err)
		if resp.AttemptId == "" {
			time.Sleep(10 * time.Millisecond)
			continue
		}
		req := pmetricotlp.NewExportRequest()
		require.NoError(t, req.UnmarshalProto(resp.Payload))
		require.Equal(t, 2, req.Metrics().DataPointCount())
		var names []string
		for _, resource := range req.Metrics().ResourceMetrics().All() {
			for _, scope := range resource.ScopeMetrics().All() {
				for _, m := range scope.Metrics().All() {
					names = append(names, m.Name())
				}
			}
		}
		require.ElementsMatch(t, []string{"batch_first", "batch_second"}, names)
		_, err = client.ReportResult(ctx, &wire.ReportResultRequest{AttemptId: resp.AttemptId, Result: wire.Result_ACCEPTED})
		require.NoError(t, err)
		return
	}
}
