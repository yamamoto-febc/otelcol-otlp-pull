package otlppullreceiver

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"
	"go.opentelemetry.io/collector/receiver"
	"go.opentelemetry.io/collector/receiver/receiverhelper"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

// Config sets the Source addresses and polling options for Central.
type Config struct {
	configgrpc.ClientConfig `mapstructure:",squash"`
	Endpoints               []string      `mapstructure:"endpoints"`
	PollInterval            time.Duration `mapstructure:"poll_interval"`
	Timeout                 time.Duration `mapstructure:"timeout"`
}

func defaultConfig() component.Config {
	return &Config{ClientConfig: configgrpc.NewDefaultClientConfig(), PollInterval: time.Second, Timeout: 5 * time.Second}
}

func (c *Config) Validate() error {
	if c.PollInterval <= 0 || c.Timeout <= 0 {
		return errors.New("positive poll_interval and timeout are required")
	}
	if (c.Endpoint != "" && len(c.Endpoints) > 0) || len(c.targets()) == 0 || len(c.Endpoints) > 64 {
		return errors.New("configure either endpoint or 1 to 64 endpoints")
	}
	seen := make(map[string]bool)
	for _, ep := range c.targets() {
		if ep == "" || seen[ep] {
			return errors.New("endpoints must be nonempty and unique")
		}
		seen[ep] = true
		client := c.ClientConfig
		client.Endpoint = ep
		if err := client.Validate(); err != nil {
			return err
		}
	}
	return nil
}

func (c *Config) targets() []string {
	if c.Endpoint != "" {
		return []string{c.Endpoint}
	}
	return c.Endpoints
}

// NewFactory creates receivers with a separate poll loop per signal and endpoint.
func NewFactory() receiver.Factory {
	return receiver.NewFactory(component.MustNewType("otlp_pull"), defaultConfig,
		receiver.WithLogs(logs, component.StabilityLevelDevelopment),
		receiver.WithTraces(traces, component.StabilityLevelDevelopment),
		receiver.WithMetrics(metrics, component.StabilityLevelDevelopment))
}

func metrics(_ context.Context, set receiver.Settings, cfg component.Config, next consumer.Metrics) (receiver.Metrics, error) {
	p, err := newPoller(set, cfg, wire.Signal_METRICS)
	if err != nil {
		return nil, err
	}
	p.consume = func(ctx context.Context, payload []byte) error {
		req := pmetricotlp.NewExportRequest()
		if err := decode(req, payload); err != nil {
			return err
		}
		md := req.Metrics()
		count := md.DataPointCount()
		ctx = p.obs.StartMetricsOp(ctx)
		err := next.ConsumeMetrics(ctx, md)
		p.obs.EndMetricsOp(ctx, "protobuf", count, err)
		return err
	}
	return p, nil
}

func logs(_ context.Context, set receiver.Settings, cfg component.Config, next consumer.Logs) (receiver.Logs, error) {
	p, err := newPoller(set, cfg, wire.Signal_LOGS)
	if err != nil {
		return nil, err
	}
	p.consume = func(ctx context.Context, payload []byte) error {
		req := plogotlp.NewExportRequest()
		if err := decode(req, payload); err != nil {
			return err
		}
		md := req.Logs()
		count := md.LogRecordCount()
		ctx = p.obs.StartLogsOp(ctx)
		err := next.ConsumeLogs(ctx, md)
		p.obs.EndLogsOp(ctx, "protobuf", count, err)
		return err
	}
	return p, nil
}

func traces(_ context.Context, set receiver.Settings, cfg component.Config, next consumer.Traces) (receiver.Traces, error) {
	p, err := newPoller(set, cfg, wire.Signal_TRACES)
	if err != nil {
		return nil, err
	}
	p.consume = func(ctx context.Context, payload []byte) error {
		req := ptraceotlp.NewExportRequest()
		if err := decode(req, payload); err != nil {
			return err
		}
		md := req.Traces()
		count := md.SpanCount()
		ctx = p.obs.StartTracesOp(ctx)
		err := next.ConsumeTraces(ctx, md)
		p.obs.EndTracesOp(ctx, "protobuf", count, err)
		return err
	}
	return p, nil
}

func decode(req interface {
	UnmarshalProto([]byte) error
	ValidateUTF8() bool
}, payload []byte) error {
	if err := req.UnmarshalProto(payload); err != nil {
		return consumererror.NewPermanent(err)
	}
	if !req.ValidateUTF8() {
		return consumererror.NewPermanent(errors.New("invalid UTF-8 in OTLP request"))
	}
	return nil
}

func newPoller(set receiver.Settings, cfg component.Config, signal wire.Signal) (*poller, error) {
	obs, err := receiverhelper.NewObsReport(receiverhelper.ObsReportSettings{
		ReceiverID: set.ID, Transport: "grpc", ReceiverCreateSettings: set,
	})
	if err != nil {
		return nil, err
	}
	return &poller{cfg: cfg.(*Config), set: set, signal: signal, obs: obs}, nil
}
