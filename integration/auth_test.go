//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

func TestTLSAndAuth(t *testing.T) {
	setup(t)
	dir := t.TempDir()
	t.Setenv("AUTH_DIR", dir)
	cert, key := filepath.Join(dir, "server.pem"), filepath.Join(dir, "server.key")
	//nolint:gosec // G204: fixed openssl arguments and paths in t.TempDir.
	gen := exec.Command("openssl", "req", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1", "-subj", "/CN=localhost", "-addext", "subjectAltName=IP:127.0.0.1", "-keyout", key, "-out", cert)
	require.NoError(t, gen.Run())
	password := rand.Text()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "password"), []byte(password), 0600))
	hash := exec.Command("htpasswd", "-niB", "central")
	hash.Stdin = strings.NewReader(password + "\n")
	data, err := hash.Output()
	require.NoError(t, err)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "htpasswd"), data, 0600))
	// Keep the attempt alive while both RPCs are exercised independently.
	config, err := os.ReadFile("../examples/secure-source.yaml")
	require.NoError(t, err)
	file, err := os.CreateTemp(dir, "source-*.yaml")
	require.NoError(t, err)
	_, err = file.Write(bytes.Replace(config, []byte("timeout: 3s"), []byte("timeout: 30s"), 1))
	require.NoError(t, err)
	require.NoError(t, file.Close())
	startConfig(t, os.Getenv("OTLP_PULL_COLLECTOR"), file.Name())
	sendMetric(t, "authenticated")
	ca, err := os.ReadFile(cert) //nolint:gosec // G304: file created in t.TempDir
	require.NoError(t, err)
	roots := x509.NewCertPool()
	require.True(t, roots.AppendCertsFromPEM(ca))
	client := func(roots *x509.CertPool, name string) wire.OTLPPullServiceClient {
		conn, err := grpc.NewClient(os.Getenv("SOURCE"), grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{
			RootCAs: roots, ServerName: name, MinVersion: tls.VersionTLS12,
		})))
		require.NoError(t, err)
		t.Cleanup(func() { require.NoError(t, conn.Close()) })
		return wire.NewOTLPPullServiceClient(conn)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	basic := func(secret string) context.Context {
		token := base64.StdEncoding.EncodeToString([]byte("central:" + secret))
		return metadata.AppendToOutgoingContext(ctx, "authorization", "Basic "+token)
	}
	valid := basic(password)
	trusted := client(roots, "")
	// Authentication must precede reading the request, including the size check.
	oversized := &wire.ReportResultRequest{AttemptId: strings.Repeat("x", 1<<20), Result: wire.Result_ACCEPTED}
	_, err = trusted.ReportResult(ctx, oversized)
	require.Equal(t, codes.Unauthenticated, status.Code(err))
	_, err = trusted.ReportResult(valid, oversized)
	require.Equal(t, codes.ResourceExhausted, status.Code(err))

	denied := []struct {
		name   string
		client wire.OTLPPullServiceClient
		ctx    context.Context
		want   codes.Code
	}{
		{"untrusted_ca", client(x509.NewCertPool(), ""), valid, codes.Unavailable},
		{"san_mismatch", client(roots, "wrong.invalid"), valid, codes.Unavailable},
		{"missing_auth", trusted, ctx, codes.Unauthenticated},
		{"wrong_password", trusted, basic(rand.Text()), codes.Unauthenticated},
	}
	pull := &wire.PullRequest{Signal: wire.Signal_METRICS}
	for _, tc := range denied {
		call, cancel := context.WithTimeout(tc.ctx, 3*time.Second)
		resp, err := tc.client.Pull(call, pull)
		cancel()
		require.Equal(t, tc.want, status.Code(err), "%s: Pull", tc.name)
		require.Nil(t, resp)
	}

	// Rejected requests must leave the original data available to its reader.
	var claimed *wire.PullResponse
	for claimed.GetAttemptId() == "" {
		claimed, err = trusted.Pull(valid, pull)
		require.NoError(t, err)
		if claimed.GetAttemptId() == "" {
			time.Sleep(10 * time.Millisecond)
		}
	}
	req := pmetricotlp.NewExportRequest()
	require.NoError(t, req.UnmarshalProto(claimed.Payload))
	require.Equal(t, "authenticated", req.Metrics().ResourceMetrics().At(0).ScopeMetrics().At(0).Metrics().At(0).Name())
	report := &wire.ReportResultRequest{AttemptId: claimed.AttemptId, Result: wire.Result_ACCEPTED}
	for _, tc := range denied {
		call, cancel := context.WithTimeout(tc.ctx, 3*time.Second)
		_, err := tc.client.ReportResult(call, report)
		cancel()
		require.Equal(t, tc.want, status.Code(err), "%s: ReportResult", tc.name)
	}
	_, err = trusted.ReportResult(valid, report)
	require.NoError(t, err)
	_, err = trusted.ReportResult(valid, report)
	require.Equal(t, codes.NotFound, status.Code(err))

	sendMetric(t, "authenticated_pipeline")
	start(t, "secure-central").wait(t, "authenticated_pipeline")
}
