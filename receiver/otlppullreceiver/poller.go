package otlppullreceiver

import (
	"context"
	"errors"
	"sync"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/receiver"
	"go.opentelemetry.io/collector/receiver/receiverhelper"
	"go.uber.org/zap"
	"google.golang.org/grpc"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

type poller struct {
	cfg     *Config
	set     receiver.Settings
	signal  wire.Signal
	obs     *receiverhelper.ObsReport
	consume func(context.Context, []byte) error
	cancel  context.CancelFunc
	wg      sync.WaitGroup
}

func (p *poller) Start(ctx context.Context, host component.Host) error {
	run, cancel := context.WithCancel(context.Background())
	p.cancel = cancel
	var connections []*grpc.ClientConn
	for _, endpoint := range p.cfg.targets() {
		client := p.cfg.ClientConfig
		client.Endpoint = endpoint
		conn, err := client.ToClientConn(ctx, host.GetExtensions(), p.set.TelemetrySettings,
			configgrpc.WithGrpcDialOption(grpc.WithDisableRetry()),
			configgrpc.WithGrpcDialOption(grpc.WithDefaultCallOptions(grpc.MaxCallRecvMsgSize(4<<20))),
		)
		if err != nil {
			cancel()
			for _, opened := range connections {
				if closeErr := opened.Close(); closeErr != nil {
					p.set.Logger.Warn("Failed to close partially initialized connection", zap.Error(closeErr))
				}
			}
			return err
		}
		connections = append(connections, conn)
	}
	for i, conn := range connections {
		endpoint := p.cfg.targets()[i]
		p.wg.Go(func() {
			defer func() {
				if err := conn.Close(); err != nil {
					p.set.Logger.Warn("Failed to close connection", zap.Error(err))
				}
			}()
			p.poll(run, endpoint, wire.NewOTLPPullServiceClient(conn))
		})
	}
	return nil
}

func (p *poller) Shutdown(ctx context.Context) error {
	if p.cancel != nil {
		p.cancel()
	}
	// Even after the deadline, wait for workers to release their connections.
	p.wg.Wait()
	return ctx.Err()
}

func (p *poller) poll(ctx context.Context, endpoint string, client wire.OTLPPullServiceClient) {
	var nextWarning time.Time
	for ctx.Err() == nil {
		found, err := p.once(ctx, client)
		if err == nil {
			nextWarning = time.Time{}
		} else if ctx.Err() == nil && time.Now().After(nextWarning) {
			p.set.Logger.Warn("OTLP Pull poll failed", zap.String("endpoint", endpoint), zap.String("signal", p.signal.String()), zap.Error(err))
			nextWarning = time.Now().Add(30 * time.Second)
		}
		if found && err == nil {
			continue
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(p.cfg.PollInterval):
		}
	}
}

func (p *poller) once(ctx context.Context, client wire.OTLPPullServiceClient) (bool, error) {
	pull, cancel := context.WithTimeout(ctx, p.cfg.Timeout)
	resp, err := client.Pull(pull, &wire.PullRequest{Signal: p.signal})
	cancel()
	if err != nil {
		return false, err
	}
	if resp.AttemptId == "" {
		if len(resp.Payload) > 0 {
			return false, errors.New("payload without attempt ID")
		}
		return false, nil
	}
	if err := ctx.Err(); err != nil {
		return true, err
	}
	result := wire.Result_ACCEPTED
	if len(resp.Payload) > wire.MaxPayload {
		result = wire.Result_PERMANENT
	} else {
		consume, finish := context.WithTimeout(ctx, p.cfg.Timeout)
		err := p.consume(consume, resp.Payload)
		finish()
		if consumererror.IsPermanent(err) {
			result = wire.Result_PERMANENT
		} else if err != nil {
			result = wire.Result_RETRYABLE
		}
	}
	if ctx.Err() != nil {
		return true, ctx.Err()
	}
	report, finish := context.WithTimeout(ctx, p.cfg.Timeout)
	defer finish()
	_, err = client.ReportResult(report, &wire.ReportResultRequest{AttemptId: resp.AttemptId, Result: result})
	return true, err
}
