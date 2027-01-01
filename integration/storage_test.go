//go:build integration

package integration

import (
	"encoding/json"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Reject at the queue or free space before dispatch.
// In these regression scenarios, each accepted request must arrive once.
func TestStorageLimit(t *testing.T) {
	setup(t)
	for _, mode := range []string{"queue_first", "raise_before_dispatch", "remove_before_dispatch"} {
		t.Run(mode, func(t *testing.T) { checkStorage(t, mode, false) })
	}
}

// Observe failures over the original 10-second window, then retry and restart with more space.
func TestStorageAtCapacity(t *testing.T) {
	setup(t)
	for _, mode := range []string{"in_place", "restart_same", "push"} {
		t.Run(mode, func(t *testing.T) { checkStorage(t, mode, true) })
	}
}

func checkStorage(t *testing.T, mode string, characterize bool) {
	t.Helper()
	ingress, endpoint := address(t), address(t)
	dir := t.TempDir()
	size := 128
	if mode == "queue_first" {
		size = 2
	}
	startSource := func(limit int) node {
		transport := "otlp_pull"
		if mode == "push" {
			transport = "otlp_grpc"
		}
		cfg := fmt.Sprintf(`%s: {endpoint: %s, timeout: 10s, sending_queue: {storage: file_storage, sizer: requests, queue_size: %d, num_consumers: 1}, retry_on_failure: {initial_interval: 100ms, max_interval: 1s, max_elapsed_time: 0s}}
extensions: {file_storage: {directory: %s, fsync: true, max_size: %d}}`, transport, endpoint, size, dir, limit)
		if mode == "push" {
			cfg = strings.Replace(cfg, "endpoint:", "tls: {insecure: true}, compression: none, endpoint:", 1)
		}
		return launch(t, true, otlpInput(ingress), cfg, "metrics")
	}
	const capBytes = 1 << 20
	source := startSource(capBytes)
	client := pmetricotlp.NewGRPCClient(connection(t, ingress))
	expected := map[string]time.Time{}
	l := &ledger{items: make(map[string][]receipt)}
	started := time.Now()
	var progress []map[string]any
	observe := func(phase string) sample {
		s := source.sample(t)
		progress = append(progress, map[string]any{"phase": phase, "ms": time.Since(started).Milliseconds(), "queue": s.Queue, "sent": s.Sent, "failed": s.Failed, "received": l.count(), "bytes": storageBytes(t, dir)})
		return s
	}
	var logs []string
	collectLogs := func() {
		for _, line := range strings.Split(source.output(), "\n") {
			for _, marker := range []string{"Failed to dispatch item", "Error deleting item", "Failed updating currently dispatched", "Loaded queue metadata", "Failed retrieving item", "Failed unmarshalling item", "Errors occurred while moving", "Will retry the request"} {
				if strings.Contains(line, marker) {
					logs = append(logs, line[strings.Index(line, marker):])
					break
				}
			}
		}
	}
	restart := func(limit int) {
		source.stop(t, false)
		collectLogs()
		source = startSource(limit)
		observe("restarted")
	}
	padding := strings.Repeat("x", 128<<10)
	var accepted []string
	var rejected, rejection string
	for i := range 32 {
		id := fmt.Sprintf("m%d", i)
		err := sendPoint(t.Context(), client, i, padding)
		observe("offer")
		if err != nil {
			require.Equal(t, codes.Unavailable, status.Code(err), err)
			rejected, rejection = id, err.Error()
			break
		}
		expected[id] = time.Now()
		accepted = append(accepted, id)
	}
	require.NotEmpty(t, accepted)
	require.NotEmpty(t, rejected)
	if mode == "queue_first" {
		require.Contains(t, rejection, "sending queue is full")
		require.Len(t, accepted, size)
	} else {
		require.Contains(t, rejection, "storage extension has run out of available space")
	}
	switch mode {
	case "raise_before_dispatch":
		restart(2 * capBytes)
	case "remove_before_dispatch":
		restart(0)
	case "restart_same":
		restart(capBytes)
	}
	input := pullInput([]string{endpoint}, 10*time.Millisecond)
	if mode == "push" {
		input = otlpInput(endpoint)
	}
	resumed := time.Now()
	launch(t, false, input, otlpOutput(l.sink(t, 0)), "metrics")
	// Keep the full observation window. A failed dispatch can also empty the queue.
	deadline := resumed.Add(10 * time.Second)
	var after sample
	for {
		after = observe("drain")
		if (after.Queue == 0 && l.count() == len(expected)) || time.Now().After(deadline) {
			break
		}
		time.Sleep(200 * time.Millisecond)
	}
	missing, dupes := l.verify(t, expected)
	received := func() []string {
		l.mu.Lock()
		defer l.mu.Unlock()
		ids := []string{}
		for id, items := range l.items {
			for range items {
				ids = append(ids, id)
			}
		}
		slices.Sort(ids)
		return ids
	}
	beforeReopen := received()
	var drainMs *int64
	if missing == 0 {
		l.mu.Lock()
		var elapsed int64
		for _, items := range l.items {
			elapsed = max(elapsed, items[0].at.Sub(resumed).Milliseconds())
		}
		l.mu.Unlock()
		drainMs = &elapsed
	}
	if characterize && missing > 0 {
		restart(0)
		source.waitFor(t, func(s sample) bool { return s.Queue == 0 })
		observe("reopened")
	}
	remaining, finalDupes := l.verify(t, expected)
	finalIDs := received()
	// A fresh point distinguishes a drained queue from a stuck worker.
	if characterize && missing > 0 {
		require.NoError(t, sendPoint(t.Context(), pmetricotlp.NewGRPCClient(connection(t, ingress)), 99, ""))
		source.waitFor(t, func(s sample) bool { return s.Queue == 0 && s.Sent > 0 })
		observe("probe")
		l.mu.Lock()
		require.Len(t, l.items["m99"], 1)
		l.mu.Unlock()
	}
	collectLogs()
	result(t, map[string]any{
		"storage": mode, "os": runtime.GOOS, "page_bytes": os.Getpagesize(), "accepted_ids": accepted, "rejected_id": rejected, "rejection": rejection,
		"received_ids": beforeReopen, "after_reopen_ids": finalIDs, "missing": missing, "missing_after_reopen": remaining, "duplicates": finalDupes, "drain_ms": drainMs,
		"progress": progress, "logs": logs,
	})
	require.Zero(t, dupes)
	require.Zero(t, finalDupes)
	require.Zero(t, after.Queue)
	if !characterize || missing == 0 {
		require.Zero(t, remaining)
		return
	}
	// Attribute a missing ID to storage only if the helper reports a failure before transport.
	dispatchErrors, requeueErrors := 0, 0
	for _, line := range logs {
		if strings.HasPrefix(line, "Errors occurred while moving items for dispatching back to queue") {
			require.Equal(t, "restart_same", mode)
			_, fields, ok := strings.Cut(line, "\t")
			require.True(t, ok)
			var message struct {
				ErrorCount int `json:"errorCount"`
			}
			require.NoError(t, json.Unmarshal([]byte(fields), &message))
			require.Positive(t, message.ErrorCount)
			requeueErrors += message.ErrorCount
		}
		if strings.Contains(line, "Failed to dispatch item") && strings.Contains(line, "storage extension has run out of available space") {
			dispatchErrors++
		}
	}
	require.Equal(t, missing, dispatchErrors+requeueErrors)
	require.Equal(t, missing, remaining, "unexpected delivery after reopening")
	require.Zero(t, after.Failed)
	require.Equal(t, int64(len(beforeReopen)), after.Sent)
	t.Logf("Storage fault: %d accepted IDs missing, %d still missing after reopening", missing, remaining)
}
