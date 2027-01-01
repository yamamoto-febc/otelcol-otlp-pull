package otlppullexporter

import (
	"context"
	"errors"
	"net"
	"sync"
	"sync/atomic"

	"go.opentelemetry.io/collector/component"
	"go.opentelemetry.io/collector/component/componentstatus"
	"go.opentelemetry.io/collector/config/configgrpc"
	"go.opentelemetry.io/collector/consumer/consumererror"
	"go.opentelemetry.io/collector/exporter"
	"go.opentelemetry.io/collector/exporter/exporterhelper"
	"go.uber.org/zap"
	"google.golang.org/grpc"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

// Use the shared config pointer to identify the listener for all signals in an instance.
type servers struct {
	mu      sync.Mutex
	running map[*Config]*server
}

type server struct {
	addr string
	grpc *grpc.Server
	rendezvous
	signals map[wire.Signal]bool
	stopped chan struct{}
}

type lifecycle struct {
	servers     *servers
	cfg         *Config
	set         exporter.Settings
	signal      wire.Signal
	helper      component.Component
	server      *server
	stop        context.CancelFunc
	stopping    context.Context
	inFlight    atomic.Int32
	shutdown    sync.Once
	shutdownErr error
}

func (l *lifecycle) options() []exporterhelper.Option {
	return []exporterhelper.Option{
		exporterhelper.WithQueue(l.cfg.Queue),
		exporterhelper.WithRetry(l.cfg.Retry),
		exporterhelper.WithTimeout(l.cfg.TimeoutConfig),
	}
}

func (l *lifecycle) Start(ctx context.Context, host component.Host) error {
	if err := l.attach(ctx, host); err != nil {
		return errors.Join(err, l.Shutdown(ctx))
	}
	l.stopping, l.stop = context.WithCancel(context.Background())
	if err := l.helper.Start(ctx, host); err != nil {
		return errors.Join(err, l.Shutdown(ctx))
	}
	return nil
}

func (l *lifecycle) attach(ctx context.Context, host component.Host) error {
	f := l.servers
	f.mu.Lock()
	defer f.mu.Unlock()
	s := f.running[l.cfg]
	if s == nil {
		extensions := host.GetExtensions()
		g, err := l.cfg.ToServer(ctx, extensions, l.set.TelemetrySettings,
			configgrpc.WithGrpcServerOption(grpc.WaitForHandlers(true)))
		if err != nil {
			return err
		}
		registrar, err := l.cfg.ServiceRegistrar(ctx, extensions, g)
		if err != nil {
			g.Stop()
			return err
		}
		listener, err := l.cfg.ToListener(ctx, extensions)
		if err != nil {
			g.Stop()
			return err
		}
		s = &server{
			addr: listener.Addr().String(), grpc: g,
			signals: make(map[wire.Signal]bool), stopped: make(chan struct{}),
		}
		s.active = make(map[string]*attempt)
		wire.RegisterOTLPPullServiceServer(registrar, s)
		f.running[l.cfg] = s
		go s.serve(listener, host, l.set.Logger)
	}
	if s.signals[l.signal] {
		return errors.New("duplicate OTLP Pull exporter signal")
	}
	s.signals[l.signal] = true
	l.server = s
	return nil
}

func (s *server) serve(listener net.Listener, host component.Host, logger *zap.Logger) {
	// The last detach waits for the synchronous status report as well as Serve.
	defer close(s.stopped)
	if err := s.grpc.Serve(trackConnections(listener)); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		logger.Error("OTLP Pull server failed", zap.Error(err))
		componentstatus.ReportStatus(host, componentstatus.NewFatalErrorEvent(err))
	}
}

func (l *lifecycle) detach() {
	f := l.servers
	f.mu.Lock()
	s := l.server
	delete(s.signals, l.signal)
	last := len(s.signals) == 0
	if last {
		delete(f.running, l.cfg)
	}
	f.mu.Unlock()
	if last {
		s.grpc.Stop()
		<-s.stopped
	}
}

func (l *lifecycle) Shutdown(ctx context.Context) error {
	l.shutdown.Do(func() {
		// Cancel pushes first so queue workers can exit during helper shutdown.
		if l.stop != nil {
			l.stop()
		}
		// The helper registers queue metrics at construction, even if Start fails.
		l.shutdownErr = l.helper.Shutdown(ctx)
		if l.server != nil {
			l.detach()
		}
		if ctx.Err() != nil {
			l.shutdownErr = errors.Join(l.shutdownErr, ctx.Err())
		}
	})
	return l.shutdownErr
}

type exportRequest interface {
	MarshalProto() ([]byte, error)
	ValidateUTF8() bool
}

func (l *lifecycle) push(ctx context.Context, req exportRequest, size int) error {
	// Bound concurrent marshaling even when the helper queue is disabled.
	if l.inFlight.Add(1) > maxInFlight {
		l.inFlight.Add(-1)
		return errors.New("too many active OTLP Pull deliveries")
	}
	defer l.inFlight.Add(-1)
	if l.stopping == nil {
		return errors.New("OTLP Pull exporter not started")
	}
	if err := l.stopping.Err(); err != nil {
		return err
	}
	if size > wire.MaxPayload {
		return oversizedPayload
	}
	if !req.ValidateUTF8() {
		return consumererror.NewPermanent(errors.New("invalid UTF-8 in OTLP request"))
	}
	payload, err := req.MarshalProto()
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(l.stopping, cancel)
	defer stop()
	return l.server.deliver(ctx, l.signal, payload)
}
