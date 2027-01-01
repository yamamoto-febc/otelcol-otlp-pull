//go:build experiment

package integration

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
)

// Prefill the queue to avoid a five-minute wait per case.
func TestDrain(t *testing.T) {
	setup(t)
	for _, tc := range []struct {
		name                           string
		workers                        int
		persistent, fsync, batch, push bool
	}{
		{"memory", 4, false, false, false, false},
		{"sync", 4, true, true, false, false},
		{"nosync", 4, true, false, false, false},
		{"sync_one", 1, true, true, false, false},
		{"sync_batch", 4, true, true, true, false},
		{"push_sync", 4, true, true, false, true},
		{"push_nosync", 4, true, false, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const backlog = 600
			dir := t.TempDir()
			ingress, endpoint := address(t), address(t)
			queue := fmt.Sprintf("queue_size: 4096, sizer: requests, num_consumers: %d", tc.workers)
			if tc.persistent {
				queue += ", storage: file_storage"
			}
			if tc.batch {
				queue += ", batch: {sizer: items, min_size: 8, max_size: 8, flush_timeout: 250ms}"
			}
			output := fmt.Sprintf("otlp_pull: {endpoint: %s, timeout: 1s, sending_queue: {%s}, retry_on_failure: {initial_interval: 100ms, max_interval: 1s, max_elapsed_time: 0s}}", endpoint, queue)
			input := pullInput([]string{endpoint}, 10*time.Millisecond)
			if tc.push {
				output = strings.Replace(output, "otlp_pull: {", "otlp_grpc: {tls: {insecure: true}, compression: none, ", 1)
				input = otlpInput(endpoint)
			}
			if tc.persistent {
				output += fmt.Sprintf("\nextensions: {file_storage: {directory: %s, fsync: %t}}", dir, tc.fsync)
			}
			source := launch(t, true, otlpInput(ingress), output, "metrics")
			client := pmetricotlp.NewGRPCClient(connection(t, ingress))
			expected := map[string]time.Time{}
			send := func(i int) {
				require.NoError(t, sendPoint(t.Context(), client, i, ""))
				expected[fmt.Sprintf("m%d", i)] = time.Now()
			}
			fill := time.Now()
			for i := range backlog {
				send(i)
			}
			fillMs := time.Since(fill).Milliseconds()
			before := source.sample(t)
			require.Equal(t, int64(backlog), before.Queue)
			disk := storageBytes(t, dir)
			l := &ledger{items: make(map[string][]receipt)}
			start := time.Now()
			launch(t, false, input, otlpOutput(l.sink(t, 0)), "metrics")
			var progress []map[string]any
			var last time.Time
			received := 0
			for i := 0; ; i++ {
				send(backlog + i)
				time.Sleep(time.Until(start.Add(time.Duration(i+1) * 100 * time.Millisecond)))
				s := source.sample(t)
				elapsed := time.Since(start)
				progress = append(progress, map[string]any{"ms": elapsed.Milliseconds(), "queue": s.Queue, "sent": s.Sent, "failed": s.Failed})
				// Stop extra traffic so the final partial batch can flush and the gauge can reach zero.
				l.mu.Lock()
				for received < backlog {
					got := l.items[fmt.Sprintf("m%d", received)]
					if len(got) == 0 {
						break
					}
					if got[0].at.After(last) {
						last = got[0].at
					}
					received++
				}
				l.mu.Unlock()
				if received == backlog || elapsed > 60*time.Second {
					break
				}
			}
			source.waitFor(t, func(s sample) bool { return s.Queue == 0 })
			missing, duplicates := l.verify(t, expected)
			after := source.sample(t)
			result(t, map[string]any{
				"drain": tc.name, "workers": tc.workers, "fsync": tc.fsync, "batch": tc.batch,
				"backlog": backlog, "new": len(expected) - backlog, "fill_ms": fillMs, "drain_ms": last.Sub(start).Milliseconds(),
				"disk_bytes": disk, "before": before, "after": after, "progress": progress,
				"retries": strings.Count(source.output(), "Will retry the request"), "missing": missing, "duplicates": duplicates,
			})
			require.Equal(t, backlog, received)
			require.Zero(t, missing)
			require.Zero(t, duplicates)
			require.Zero(t, after.Queue)
			require.Equal(t, int64(len(expected)), after.Sent)
		})
	}
}
