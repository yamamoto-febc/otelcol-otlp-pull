//go:build experiment

package integration

import (
	"context"
	"encoding/binary"
	"fmt"
	"slices"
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

type workload struct {
	name                                   string
	receivers, workers, perSignal, padding int
	interval, pace, delay                  time.Duration
}

func TestDelivery(t *testing.T) {
	setup(t)
	for _, w := range []workload{
		{"scale1", 1, 8, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"scale2", 2, 8, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"scale4", 4, 8, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"scale8", 8, 8, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"workers1", 4, 1, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"workers2", 4, 2, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"workers4", 4, 4, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"workers16", 4, 16, 3000, 0, 10 * time.Millisecond, 0, 0},
		{"large", 1, 8, 1000, 65536, 10 * time.Millisecond, 0, 0},
		{"paced", 1, 8, 100, 0, 10 * time.Millisecond, 20 * time.Millisecond, 0},
		{"paced_large", 1, 8, 100, 65536, 10 * time.Millisecond, 20 * time.Millisecond, 0},
		{"poll100", 1, 8, 100, 0, 100 * time.Millisecond, 20 * time.Millisecond, 0},
		{"delay", 1, 8, 500, 0, 10 * time.Millisecond, 0, 5 * time.Millisecond},
		{"delay4", 4, 8, 500, 0, 10 * time.Millisecond, 0, 5 * time.Millisecond},
	} {
		for _, mode := range []string{"pull", "push"} {
			if mode == "push" && (w.receivers != 1 || w.name == "poll100") {
				continue
			}
			t.Run(w.name+"_"+mode, func(t *testing.T) { measureDelivery(t, w, mode) })
		}
	}
}

func measureDelivery(t *testing.T, w workload, mode string) {
	t.Helper()
	const signals = "metrics logs traces"
	l := &ledger{items: make(map[string][]receipt)}
	wireStats := &link{attempts: make(map[string]bool)}
	ingress, endpoint := address(t), address(t)
	output := pullOutput(endpoint, w.workers, 5*time.Second)
	if mode == "push" {
		output = strings.Replace(output, "otlp_pull: {endpoint: "+endpoint, "otlp_grpc: {tls: {insecure: true}, compression: none, endpoint: "+wireStats.relay(t, endpoint, w.delay), 1)
	}
	source := launch(t, true, otlpInput(ingress), output, signals)
	var nodes []node
	for i := range w.receivers {
		input := otlpInput(endpoint)
		if mode == "pull" {
			input = pullInput([]string{wireStats.relay(t, endpoint, w.delay)}, w.interval)
		}
		nodes = append(nodes, launch(t, false, input, otlpOutput(l.sink(t, i)), signals))
	}
	client := connection(t, ingress)
	metrics, logs, traces := pmetricotlp.NewGRPCClient(client), plogotlp.NewGRPCClient(client), ptraceotlp.NewGRPCClient(client)
	padding := strings.Repeat("x", w.padding)
	expected := make(map[string]time.Time)
	var mu sync.Mutex
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	send := func(signal string, i int) error {
		id := fmt.Sprintf("%s%d", signal, i)
		mu.Lock()
		expected[id] = time.Now()
		mu.Unlock()
		switch signal {
		case "m":
			return sendPoint(ctx, metrics, i, padding)
		case "l":
			req := plogotlp.NewExportRequest()
			record := req.Logs().ResourceLogs().AppendEmpty().ScopeLogs().AppendEmpty().LogRecords().AppendEmpty()
			record.Body().SetStr(id)
			if padding != "" {
				record.Attributes().PutStr("padding", padding)
			}
			_, err := logs.Export(ctx, req, grpc.WaitForReady(true))
			return err
		default:
			req := ptraceotlp.NewExportRequest()
			span := req.Traces().ResourceSpans().AppendEmpty().ScopeSpans().AppendEmpty().Spans().AppendEmpty()
			span.SetName(id)
			var traceID [16]byte
			if i < 0 {
				return fmt.Errorf("negative synthetic index: %d", i)
			}
			binary.BigEndian.PutUint64(traceID[:], uint64(i)+1)
			span.SetTraceID(traceID)
			span.SetSpanID([8]byte{1})
			if padding != "" {
				span.Attributes().PutStr("padding", padding)
			}
			_, err := traces.Export(ctx, req, grpc.WaitForReady(true))
			return err
		}
	}
	type usage struct {
		CPU   float64 `json:"cpu_s"`
		RSS   int64   `json:"peak_rss"`
		Items int     `json:"items"`
	}
	all := append([]node{source}, nodes...)
	usageByNode := make([]usage, len(all))
	for i, n := range all {
		s := n.sample(t)
		usageByNode[i] = usage{CPU: -s.CPU, RSS: s.RSS}
	}
	wireStats.mu.Lock()
	wireStats.bytes.Store(0)
	wireStats.pulls, wireStats.empty = 0, 0
	wireStats.mu.Unlock()
	start := time.Now()
	completed := make(chan error, 3)
	for _, signal := range []string{"m", "l", "s"} {
		go func() {
			for i := range w.perSignal {
				if w.pace > 0 {
					time.Sleep(time.Until(start.Add(time.Duration(i) * w.pace)))
				}
				if err := send(signal, i); err != nil {
					completed <- err
					return
				}
			}
			completed <- nil
		}()
	}
	total := w.perSignal * 3
	var queuePeak int64
	var end time.Time
	pending := 3
	for {
		s := source.sample(t)
		queuePeak = max(queuePeak, s.Queue)
		usageByNode[0].RSS = max(usageByNode[0].RSS, s.RSS)
		if s.Sent == int64(total) && s.Queue == 0 {
			end = time.Now()
			break
		}
		require.NoError(t, ctx.Err())
		select {
		case err := <-completed:
			require.NoError(t, err)
			pending--
		case <-time.After(50 * time.Millisecond):
		}
	}
	for range pending {
		require.NoError(t, <-completed)
	}
	if mode == "pull" {
		wireStats.waitForReports(t, total)
	}
	for i, n := range all {
		s := n.sample(t)
		usageByNode[i].CPU += s.CPU
		usageByNode[i].RSS = max(usageByNode[i].RSS, s.RSS)
	}
	missing, dupes := l.verify(t, expected)
	latency := map[string][]float64{}
	counts := map[string]int{}
	l.mu.Lock()
	for id, items := range l.items {
		signal := id[:1]
		for _, item := range items {
			usageByNode[item.receiver+1].Items++
			counts[signal]++
			latency[signal] = append(latency[signal], float64(item.at.Sub(expected[id]).Microseconds())/1000)
		}
	}
	l.mu.Unlock()
	percentiles := map[string][]float64{}
	for signal, values := range latency {
		slices.Sort(values)
		for _, p := range []int{50, 95, 99} {
			percentiles[signal] = append(percentiles[signal], values[(len(values)*p-1)/100])
		}
	}
	wireStats.mu.Lock()
	defer wireStats.mu.Unlock()
	result(t, map[string]any{
		"name": w.name, "mode": mode, "receivers": w.receivers, "workers": w.workers,
		"padding": w.padding, "pace_ms": w.pace.Milliseconds(), "poll_ms": w.interval.Milliseconds(), "delay_ms": w.delay.Milliseconds(),
		"seconds": end.Sub(start).Seconds(), "count": counts, "latency_ms": percentiles,
		"source": usageByNode[0], "central": usageByNode[1:], "queue_peak": queuePeak, "bytes": wireStats.bytes.Load(),
		"pulls": wireStats.pulls, "empty": wireStats.empty, "attempts": len(wireStats.attempts),
		"attempt_duplicates": wireStats.duplicates, "max_claimed": wireStats.peak, "reports": wireStats.reports,
		"duplicates": dupes, "missing": missing, "retries": strings.Count(source.output(), "Will retry the request"),
	})
	require.Zero(t, missing)
	require.Zero(t, dupes)
	require.Zero(t, wireStats.duplicates)
	if mode == "pull" {
		require.Len(t, wireStats.attempts, total)
		require.Equal(t, total, wireStats.reports)
		require.Zero(t, wireStats.active)
	}
}
