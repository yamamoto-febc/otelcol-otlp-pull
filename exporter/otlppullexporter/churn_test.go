//go:build load

package otlppullexporter

import (
	"context"
	"os"
	"runtime"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestConnectionChurn(t *testing.T) {
	exp, addr, reporter := startMetrics(t, func(c *Config) { c.Timeout = 10 * time.Second })
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	const n = 64
	fdCount := func() int {
		entries, err := os.ReadDir("/proc/self/fd")
		if err != nil {
			return -1
		}
		return len(entries)
	}
	_, err := reporter.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_METRICS}, grpc.WaitForReady(true))
	require.NoError(t, err)
	before := fdCount()
	for round := range 5 {
		require.NoError(t, exp.ConsumeMetrics(ctx, metric("one")))
		var wg sync.WaitGroup
		ids := make(chan string, n)
		ready := make(chan struct{})
		for range n {
			wg.Go(func() {
				conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
				if err != nil {
					t.Error(err)
					return
				}
				defer func() {
					if err := conn.Close(); err != nil {
						t.Error(err)
					}
				}()
				<-ready
				client := wire.NewOTLPPullServiceClient(conn)
				for range 8 {
					resp, err := client.Pull(ctx, &wire.PullRequest{Signal: wire.Signal_METRICS}, grpc.WaitForReady(true))
					if err != nil {
						t.Error(err)
						return
					}
					if resp.AttemptId != "" {
						ids <- resp.AttemptId
					}
				}
			})
		}
		close(ready)
		wg.Wait()
		require.Len(t, ids, 1)
		require.Equal(t, codes.OK, report(t, reporter, <-ids, wire.Result_ACCEPTED))
		t.Logf("round=%d goroutines=%d fd=%d", round, runtime.NumGoroutine(), fdCount())
	}
	if before >= 0 {
		require.Eventually(t, func() bool { return fdCount() <= before+2 }, time.Second, 10*time.Millisecond)
	}
}
