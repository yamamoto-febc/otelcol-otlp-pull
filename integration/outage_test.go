//go:build outage

package integration

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestOutage(t *testing.T) {
	duration := os.Getenv("OTLP_PULL_OUTAGE")
	require.NotEmpty(t, duration, "set OTLP_PULL_OUTAGE to a duration of at least 5s")
	setup(t)
	down, err := time.ParseDuration(duration)
	require.NoError(t, err)
	require.GreaterOrEqual(t, down, 5*time.Second)
	for _, scenario := range []string{"memory", "persistent", "expired", "disabled", "full", "restart", "kill", "memory_kill", "batch", "bytes"} {
		if down > time.Minute && scenario != "memory" && scenario != "persistent" {
			continue
		}
		t.Run(scenario, func(t *testing.T) {
			if down > time.Minute {
				t.Parallel()
			}
			l := &ledger{items: make(map[string][]receipt)}
			ingress, endpoint := address(t), address(t)
			storage := t.TempDir()
			queue := "sizer: requests, queue_size: 32768, num_consumers: 4"
			retry := "initial_interval: 100ms, max_interval: 1s, max_elapsed_time: 0s"
			switch scenario {
			case "persistent", "restart", "kill":
				queue += ", storage: file_storage"
			case "expired":
				retry = "initial_interval: 100ms, max_interval: 200ms, max_elapsed_time: 2s"
			case "disabled":
				retry = "enabled: false"
			case "full":
				queue = "sizer: items, queue_size: 8, num_consumers: 2"
			case "batch":
				queue = "sizer: items, queue_size: 32768, num_consumers: 4, batch: {min_size: 8, max_size: 8, flush_timeout: 250ms}"
			case "bytes":
				queue = "sizer: bytes, queue_size: 1024, num_consumers: 2"
			}
			startSource := func() node {
				config := fmt.Sprintf("otlp_pull: {endpoint: %s, timeout: 1s, sending_queue: {%s}, retry_on_failure: {%s}}", endpoint, queue, retry)
				if strings.Contains(queue, "storage:") {
					config += fmt.Sprintf("\nextensions: {file_storage: {directory: %s, fsync: true}}", storage)
				}
				return launch(t, true, otlpInput(ingress), config, "metrics")
			}
			startCentral := func() node {
				return launch(t, false, pullInput([]string{endpoint}, 10*time.Millisecond), otlpOutput(l.sink(t, 0)), "metrics")
			}
			source := startSource()
			central := startCentral()
			client := pmetricotlp.NewGRPCClient(connection(t, ingress))
			require.NoError(t, sendPoint(t.Context(), client, -1, ""))
			source.waitFor(t, func(s sample) bool { return s.Sent == 1 })
			central.stop(t, false)
			expected := make(map[string]time.Time)
			rejected, attempted := 0, 0
			var peakRSS, peakQueue int64
			send := func() {
				id := attempted
				attempted++
				now := time.Now()
				err := sendPoint(t.Context(), client, id, "")
				if err != nil {
					require.Equal(t, codes.Unavailable, status.Code(err), err)
					rejected++
					return
				}
				expected[fmt.Sprintf("m%d", id)] = now
			}
			start := time.Now()
			for i := range int(down / (100 * time.Millisecond)) {
				time.Sleep(time.Until(start.Add(time.Duration(i) * 100 * time.Millisecond)))
				send()
				if i%10 == 0 {
					s := source.sample(t)
					peakRSS = max(peakRSS, s.RSS)
					peakQueue = max(peakQueue, s.Queue)
				}
			}
			time.Sleep(time.Until(start.Add(down)))
			before := source.sample(t)
			peakRSS = max(peakRSS, before.RSS)
			peakQueue = max(peakQueue, before.Queue)
			var disk int64
			files, err := os.ReadDir(storage)
			require.NoError(t, err)
			for _, file := range files {
				info, err := file.Info()
				require.NoError(t, err)
				disk += info.Size()
			}
			retries := 0
			if scenario == "restart" || scenario == "kill" || scenario == "memory_kill" {
				source.stop(t, scenario != "restart")
				retries = strings.Count(source.output(), "Will retry the request")
				source = startSource()
			}
			offline := len(expected)
			resumed := time.Now()
			startCentral()
			// Keep sending during recovery. Check the queue for outstanding retries.
			var last time.Time
			for i := range 50 {
				time.Sleep(time.Until(resumed.Add(time.Duration(i) * 100 * time.Millisecond)))
				send()
			}
			// A slow persistent queue can take longer than the outage itself to drain.
			var progress []map[string]any
			for {
				s := source.sample(t)
				elapsed := time.Since(resumed)
				progress = append(progress, map[string]any{"ms": elapsed.Milliseconds(), "queue": s.Queue, "sent": s.Sent, "failed": s.Failed})
				if s.Queue == 0 || elapsed >= 2*time.Minute {
					break
				}
				time.Sleep(time.Second)
			}

			after := source.sample(t)
			l.mu.Lock()
			delete(l.items, "m-1")
			old := 0
			for id := range l.items {
				if expected[id].Before(resumed) {
					old++
					if l.items[id][0].at.After(last) {
						last = l.items[id][0].at
					}
				}
			}
			l.mu.Unlock()
			var drain time.Duration
			if old > 0 {
				drain = last.Sub(resumed)
			}
			missing, dupes := l.verify(t, expected)
			var missingIDs []string
			l.mu.Lock()
			for id := range expected {
				if len(l.items[id]) == 0 {
					missingIDs = append(missingIDs, id)
				}
			}
			l.mu.Unlock()
			slices.Sort(missingIDs)
			require.Len(t, missingIDs, missing)
			for _, id := range missingIDs {
				require.True(t, expected[id].Before(resumed), "missing post-recovery input %s", id)
			}
			result(t, map[string]any{
				"scenario": scenario, "down_s": down.Seconds(), "offered": attempted, "accepted_offline": offline,
				"rejected": rejected, "offline_delivered": old, "accepted": len(expected), "missing": missing, "missing_ids": missingIDs, "duplicates": dupes,
				"peak_rss": peakRSS, "peak_queue": peakQueue, "at_resume": before, "after": after, "disk_bytes": disk,
				"progress": progress, "drain_ms": drain.Milliseconds(), "retries": retries + strings.Count(source.output(), "Will retry the request"),
			})
			require.Zero(t, after.Queue, source.output())
			require.Zero(t, dupes)
			if scenario == "disabled" || scenario == "expired" || scenario == "memory_kill" {
				require.Positive(t, missing)
				if scenario == "memory_kill" {
					require.Equal(t, offline, missing, "the killed memory queue held all offline inputs")
				} else {
					// With retries disabled or expired, count each missing point as a send failure.
					require.Equal(t, int64(missing), after.Failed)
				}
			} else {
				require.Zero(t, missing)
			}
			if scenario == "full" || scenario == "bytes" {
				require.Positive(t, rejected)
			} else {
				require.Zero(t, rejected)
			}
		})
	}
}
