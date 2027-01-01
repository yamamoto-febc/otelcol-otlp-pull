package otlppullexporter

import (
	"context"
	"errors"
	"time"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/config/configoptional"
	"go.opentelemetry.io/collector/config/configretry"
	"go.opentelemetry.io/collector/consumer"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.opentelemetry.io/collector/pdata/plog"
	"go.opentelemetry.io/collector/pdata/plog/plogotlp"
	"go.opentelemetry.io/collector/pdata/pmetric"
	"go.opentelemetry.io/collector/pdata/pmetric/pmetricotlp"
	"go.opentelemetry.io/collector/pdata/ptrace"
	"go.opentelemetry.io/collector/pdata/ptrace/ptraceotlp"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

const maxInFlight = 64

// Config sets the Source listener, attempt timeout, queue and retry policy.
type Config struct {
	configgrpc.ServerConfig      `mapstructure:",squash"`
	exporterhelper.TimeoutConfig `mapstructure:",squash"`
	Queue                        configoptional.Optional[exporterhelper.QueueBatchConfig] `mapstructure:"sending_queue"`
	Retry                        configretry.BackOffConfig                                `mapstructure:"retry_on_failure"`
}

func defaultConfig() component.Config {
	server := configgrpc.NewDefaultServerConfig()
	server.NetAddr.Endpoint = "127.0.0.1:14317"
	server.MaxRecvMsgSizeMiB = 1
	server.MaxConcurrentStreams = 32
	q := exporterhelper.NewDefaultQueueConfig()
	q.NumConsumers = 2
	q.QueueSize = 128
	return &Config{
		ServerConfig:  server,
		TimeoutConfig: exporterhelper.TimeoutConfig{Timeout: 10 * time.Second},
		Queue:         configoptional.Some(q),
		Retry:         configretry.NewDefaultBackOffConfig(),
	}
}

func (c *Config) Validate() error {
	if c.NetAddr.Endpoint == "" || c.Timeout <= 0 {
		return errors.New("endpoint and positive timeout are required")
	}
	if c.Queue.HasValue() && c.Queue.Get().NumConsumers > maxInFlight {
		return errors.New("sending_queue.num_consumers must not exceed 64")
	}
	return c.ServerConfig.Validate()
}

// NewFactory creates exporters that share a listener across signals of one instance.
func NewFactory() exporter.Factory {
	f := &servers{running: make(map[*Config]*server)}
	return exporter.NewFactory(component.MustNewType("otlp_pull"), defaultConfig,
		exporter.WithLogs(f.logs, component.StabilityLevelDevelopment),
		exporter.WithTraces(f.traces, component.StabilityLevelDevelopment),
		exporter.WithMetrics(f.metrics, component.StabilityLevelDevelopment))
}

type metricsExporter struct {
	consumer.Metrics
	*lifecycle
}

func (f *servers) metrics(ctx context.Context, set exporter.Settings, config component.Config) (exporter.Metrics, error) {
	l := &lifecycle{servers: f, cfg: config.(*Config), set: set, signal: wire.Signal_METRICS}
	helper, err := exporterhelper.NewMetrics(ctx, set, config, func(ctx context.Context, md pmetric.Metrics) error {
		return l.push(ctx, pmetricotlp.NewExportRequestFromMetrics(md), (&pmetric.ProtoMarshaler{}).MetricsSize(md))
	}, l.options()...)
	if err != nil {
		return nil, err
	}
	l.helper = helper
	return &metricsExporter{helper, l}, nil
}

type logsExporter struct {
	consumer.Logs
	*lifecycle
}

func (f *servers) logs(ctx context.Context, set exporter.Settings, config component.Config) (exporter.Logs, error) {
	l := &lifecycle{servers: f, cfg: config.(*Config), set: set, signal: wire.Signal_LOGS}
	helper, err := exporterhelper.NewLogs(ctx, set, config, func(ctx context.Context, md plog.Logs) error {
		return l.push(ctx, plogotlp.NewExportRequestFromLogs(md), (&plog.ProtoMarshaler{}).LogsSize(md))
	}, l.options()...)
	if err != nil {
		return nil, err
	}
	l.helper = helper
	return &logsExporter{helper, l}, nil
}

type tracesExporter struct {
	consumer.Traces
	*lifecycle
}

func (f *servers) traces(ctx context.Context, set exporter.Settings, config component.Config) (exporter.Traces, error) {
	l := &lifecycle{servers: f, cfg: config.(*Config), set: set, signal: wire.Signal_TRACES}
	helper, err := exporterhelper.NewTraces(ctx, set, config, func(ctx context.Context, md ptrace.Traces) error {
		return l.push(ctx, ptraceotlp.NewExportRequestFromTraces(md), (&ptrace.ProtoMarshaler{}).TracesSize(md))
	}, l.options()...)
	if err != nil {
		return nil, err
	}
	l.helper = helper
	return &tracesExporter{helper, l}, nil
}
