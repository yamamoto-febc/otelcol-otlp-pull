//go:build integration

package integration

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
)

// Prove individual reachability independently of scheduling under contention.
func TestReceiverReachability(t *testing.T) {
	setup(t)
	ingress, endpoint := address(t), address(t)
	source := launch(t, true, otlpInput(ingress), pullOutput(endpoint, 1, 2*time.Second), "metrics")
	client := pmetricotlp.NewGRPCClient(connection(t, ingress))
	l := &ledger{items: make(map[string][]receipt)}
	for i := range 3 {
		receiver := launch(t, false, pullInput([]string{endpoint}, 10*time.Millisecond), otlpOutput(l.sink(t, i)), "metrics")
		require.NoError(t, sendPoint(t.Context(), client, i, ""))
		source.waitFor(t, func(s sample) bool { return s.Sent == int64(i+1) })
		receiver.stop(t, false)
		l.mu.Lock()
		got := append([]receipt(nil), l.items[fmt.Sprintf("m%d", i)]...)
		l.mu.Unlock()
		require.Len(t, got, 1)
		require.Equal(t, i, got[0].receiver)
	}
	require.Equal(t, 3, l.count())
}

func TestFleet(t *testing.T) {
	setup(t)
	for _, topology := range []string{"shared", "static", "mixed"} {
		t.Run(topology, func(t *testing.T) {
			l := &ledger{items: make(map[string][]receipt)}
			const batch = 80
			var endpoints []string
			var clients []pmetricotlp.GRPCClient
			var sources []node
			traffic := &link{attempts: make(map[string]bool)}
			n := 2
			if topology == "shared" {
				n = 1
			}
			for range n {
				ingress, endpoint := address(t), address(t)
				sources = append(sources, launch(t, true, otlpInput(ingress), pullOutput(endpoint, 4, 2*time.Second), "metrics"))
				endpoints = append(endpoints, traffic.relay(t, endpoint, 0))
				clients = append(clients, pmetricotlp.NewGRPCClient(connection(t, ingress)))
			}
			startReceiver := func(i int, targets []string) node {
				return launch(t, false, pullInput(targets, 10*time.Millisecond), otlpOutput(l.sink(t, i)), "metrics")
			}
			first := startReceiver(0, endpoints[:1])
			second := startReceiver(1, endpoints[n-1:])

			send := func(offset int) {
				ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
				defer cancel()
				for i := range batch {
					require.NoError(t, sendPoint(ctx, clients[i%n], offset+i, ""))
					time.Sleep(2 * time.Millisecond)
				}
				require.Eventually(t, func() bool { return l.count() == offset+batch }, 10*time.Second, 10*time.Millisecond)
				// Wait for Source to record each result since receipts can precede ReportResult.
				for _, source := range sources {
					source.waitFor(t, func(s sample) bool { return s.Sent == int64((offset+batch)/n) && s.Queue == 0 })
				}
				traffic.waitForReports(t, offset+batch)
			}
			send(0)
			rounds := 1
			if topology != "static" {
				startReceiver(2, endpoints)
				send(batch)
				rounds = 2
			}
			if topology == "shared" {
				first.stop(t, false)
				send(2 * batch)
				second.stop(t, true)
				send(3 * batch)
				rounds = 4
			}
			l.mu.Lock()
			defer l.mu.Unlock()
			require.Len(t, l.items, rounds*batch)
			traffic.mu.Lock()
			defer traffic.mu.Unlock()
			require.Zero(t, traffic.duplicates)
			require.Len(t, traffic.attempts, rounds*batch)
			require.Equal(t, rounds*batch, traffic.reports)
			require.Zero(t, traffic.active)
			counts := map[int]int{0: 0, 1: 0}
			if topology != "static" {
				counts[2] = 0
			}
			for i := range rounds * batch {
				got := l.items[fmt.Sprintf("m%d", i)]
				require.Len(t, got, 1)
				receiver := got[0].receiver
				if topology == "static" || (topology == "mixed" && receiver != 2) {
					require.Equal(t, i%n, receiver)
				}
				if i >= 2*batch {
					require.NotEqual(t, 0, receiver)
				}
				if i >= 3*batch {
					require.Equal(t, 2, receiver)
				}
				counts[receiver]++
			}
			// Shared Sources do not guarantee fairness among receivers.
			// With static assignments, each receiver must get data from its own Source.
			if topology == "static" {
				require.Positive(t, counts[0])
				require.Positive(t, counts[1])
			}
			t.Logf("%s: %v", topology, counts)
		})
	}
}
