//go:build linux && isolation

package integration

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The isolation script checks the SYN counter between the Push control and
// Pull delivery. The same listening Central succeeds from
// the test UID, but the real source's synchronous OTLP export must fail.
func TestBlockedPush(t *testing.T) {
	require.Equal(t, "1", os.Getenv("OTLP_PULL_ISOLATED"), "run make isolation in the isolated namespace")
	require.NotEmpty(t, os.Getenv("OTLP_PULL_SOURCE_BINARY"), "requires the isolated Source launcher")
	setup(t)
	l := &ledger{items: make(map[string][]receipt)}
	central := address(t)
	launch(t, false, otlpInput(central), otlpOutput(l.sink(t, 0)), "metrics")
	ingress := address(t)
	source := launch(t, true, otlpInput(ingress), otlpOutput(central), "metrics")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	require.NoError(t, sendPoint(ctx, pmetricotlp.NewGRPCClient(connection(t, central)), 1, ""))
	require.Eventually(t, func() bool { return l.count() == 1 }, time.Second, 10*time.Millisecond)
	err := sendPoint(ctx, pmetricotlp.NewGRPCClient(connection(t, ingress)), 2, "")
	source.wait(t, "connection refused")

	require.Error(t, err)
	require.Equal(t, codes.Unavailable, status.Code(err))
	require.Equal(t, 1, l.count())
	t.Logf("OTLP Push failed: %v", err)
}
