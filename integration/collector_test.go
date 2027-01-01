//go:build integration || outage || experiment || (linux && isolation)

package integration

import (
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

type collector struct {
	cmd  *exec.Cmd
	log  string
	done chan error
}

// Reserve distinct ports because the OS can reuse a port before a child binds it.
var allocated sync.Map

func address(t *testing.T) string {
	t.Helper()
	for {
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		addr := l.Addr().String()
		require.NoError(t, l.Close())
		if _, used := allocated.LoadOrStore(addr, true); !used {
			return addr
		}
	}
}

func setup(t *testing.T) {
	t.Helper()
	binary := os.Getenv("OTLP_PULL_COLLECTOR")
	require.True(t, filepath.IsAbs(binary), "set OTLP_PULL_COLLECTOR to the absolute OCB binary path")
	t.Setenv("SOURCE", address(t))
	t.Setenv("INGRESS", address(t))
	t.Setenv("QUEUE_DIR", t.TempDir())
	for _, key := range []string{"SOURCE_METRICS_PORT", "CENTRAL_METRICS_PORT"} {
		_, port, err := net.SplitHostPort(address(t))
		require.NoError(t, err)
		t.Setenv(key, port)
	}
}

func start(t *testing.T, config string) *collector {
	t.Helper()
	return startConfig(t, collectorBinary(config), filepath.Join("..", "examples", config+".yaml"))
}

func collectorBinary(config string) string {
	binary := os.Getenv("OTLP_PULL_COLLECTOR")
	if strings.HasSuffix(config, "source") || config == "persistent" || config == "batched" {
		if guarded := os.Getenv("OTLP_PULL_SOURCE_BINARY"); guarded != "" {
			binary = guarded
		}
	}
	return binary
}

func startConfig(t *testing.T, binary, path string) *collector {
	t.Helper()
	log, err := os.CreateTemp(t.TempDir(), "collector")
	require.NoError(t, err)
	defer func() { require.NoError(t, log.Close()) }()
	cmd := exec.Command(binary, "--config", path) //nolint:gosec // G204: explicit test binary, no shell
	cmd.Stdout, cmd.Stderr = log, log
	require.NoError(t, cmd.Start())
	p := &collector{cmd: cmd, log: log.Name(), done: make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	t.Cleanup(func() {
		if p.done != nil {
			p.stop(t, false)
		}
	})
	p.wait(t, "Everything is ready")
	return p
}

func (p *collector) output() string {
	data, _ := os.ReadFile(p.log)
	return string(data)
}

func (p *collector) wait(t *testing.T, values ...string) {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case err := <-p.done:
			p.done = nil
			t.Fatalf("collector exited: %v\n%s", err, p.output())
		default:
		}
		text := p.output()
		found := true
		for _, v := range values {
			if !strings.Contains(text, v) {
				found = false
				break
			}
		}
		if found {
			return
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("waiting for %q\n%s", values, p.output())
}

func (p *collector) stop(t *testing.T, kill bool) {
	t.Helper()
	if kill {
		require.NoError(t, p.cmd.Process.Kill())
	} else {
		require.NoError(t, p.cmd.Process.Signal(os.Interrupt))
	}
	select {
	case err := <-p.done:
		p.done = nil
		if kill {
			require.Error(t, err)
		} else {
			require.NoError(t, err, p.output())
		}
	case <-time.After(5 * time.Second):
		if err := p.cmd.Process.Kill(); err != nil {
			t.Error(err)
		}
		t.Fatal("collector did not stop")
	}
}

func connection(t *testing.T, addr string) *grpc.ClientConn {
	t.Helper()
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, conn.Close()) })
	return conn
}

func sendMetric(t *testing.T, name string) {
	t.Helper()
	req := pmetricotlp.NewExportRequest()
	metric := req.Metrics().ResourceMetrics().AppendEmpty().ScopeMetrics().AppendEmpty().Metrics().AppendEmpty()
	metric.SetName(name)
	metric.SetEmptyGauge().DataPoints().AppendEmpty().SetIntValue(17)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	_, err := pmetricotlp.NewGRPCClient(connection(t, os.Getenv("INGRESS"))).Export(ctx, req, grpc.WaitForReady(true))
	require.NoError(t, err)
}
