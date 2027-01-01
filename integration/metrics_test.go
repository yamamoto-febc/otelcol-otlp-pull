//go:build integration || outage || experiment || (linux && isolation)

package integration

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type sample struct {
	CPU         float64 `json:"cpu_s"`
	RSS         int64   `json:"rss_bytes"`
	Queue       int64   `json:"queue"`
	queueSeries int
	Failed      int64 `json:"failed"`
	Sent        int64 `json:"sent"`
}

func (n node) sample(t *testing.T) sample {
	t.Helper()
	client := http.Client{Timeout: 2 * time.Second}
	resp, err := client.Get("http://" + n.metrics + "/metrics")
	require.NoError(t, err)
	defer func() { require.NoError(t, resp.Body.Close()) }()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	data, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	var s sample
	for _, line := range strings.Split(string(data), "\n") {
		if !strings.HasPrefix(line, "otelcol_") {
			continue
		}
		fields := strings.Fields(line)
		value, err := strconv.ParseFloat(fields[len(fields)-1], 64)
		require.NoError(t, err)
		switch strings.Split(fields[0], "{")[0] {
		case "otelcol_process_cpu_seconds":
			s.CPU = value
		case "otelcol_process_memory_rss":
			s.RSS = int64(value)
		case "otelcol_exporter_queue_size":
			s.queueSeries++
			s.Queue += int64(value)
		case "otelcol_exporter_sent_metric_points", "otelcol_exporter_sent_log_records", "otelcol_exporter_sent_spans":
			s.Sent += int64(value)
		case "otelcol_exporter_send_failed_metric_points", "otelcol_exporter_send_failed_log_records", "otelcol_exporter_send_failed_spans":
			s.Failed += int64(value)
		}
	}
	require.Positive(t, s.RSS)
	return s
}

func (n node) waitFor(t *testing.T, ready func(sample) bool) {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for {
		s := n.sample(t)
		if ready(s) {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("source did not converge: %+v", s)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func result(t *testing.T, data any) {
	t.Helper()
	b, err := json.Marshal(data)
	require.NoError(t, err)
	t.Logf("RESULT %s", b)
}

func (l *ledger) verify(t *testing.T, expected map[string]time.Time) (int, int) {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	duplicates := 0
	for id, got := range l.items {
		require.Contains(t, expected, id)
		duplicates += len(got) - 1
	}
	return len(expected) - len(l.items), duplicates
}
