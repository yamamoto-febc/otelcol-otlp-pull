package otlppullexporter

import (
	"context"
	"crypto/rand"
	"errors"
	"sync"

	"go.opentelemetry.io/collector/consumer/consumererror"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/yamamoto-febc/otelcol-otlp-pull/internal/wire"
)

var oversizedPayload = consumererror.NewPermanent(errors.New("OTLP payload exceeds OTLP Pull transport limit"))

type attempt struct {
	ctx     context.Context
	signal  wire.Signal
	payload []byte
	claimed bool
	done    chan struct{}
	err     error
}

// The mutex serializes claims, cancellation and completion.
// A Pull response can outlive the attempt, so its payload stays immutable.
type rendezvous struct {
	wire.UnimplementedOTLPPullServiceServer
	mu     sync.Mutex
	active map[string]*attempt
}

func (r *rendezvous) deliver(ctx context.Context, signal wire.Signal, payload []byte) error {
	if len(payload) > wire.MaxPayload {
		return oversizedPayload
	}
	id := rand.Text()
	a := &attempt{ctx: ctx, signal: signal, payload: payload, done: make(chan struct{})}
	r.mu.Lock()
	r.active[id] = a
	r.mu.Unlock()

	select {
	case <-ctx.Done():
		r.mu.Lock()
		if r.active[id] == a {
			delete(r.active, id)
			a.err = ctx.Err()
		}
		r.mu.Unlock()
	case <-a.done:
	}
	return a.err
}

func (r *rendezvous) Pull(ctx context.Context, req *wire.PullRequest) (*wire.PullResponse, error) {
	if req.Signal < wire.Signal_METRICS || req.Signal > wire.Signal_TRACES {
		return nil, status.Error(codes.InvalidArgument, "unknown signal")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	for id, a := range r.active {
		if a.signal == req.Signal && !a.claimed && a.ctx.Err() == nil {
			a.claimed = true
			return &wire.PullResponse{AttemptId: id, Payload: a.payload}, nil
		}
	}
	return &wire.PullResponse{}, nil
}

func (r *rendezvous) ReportResult(ctx context.Context, req *wire.ReportResultRequest) (*wire.ReportResultResponse, error) {
	var err error
	switch req.Result {
	case wire.Result_ACCEPTED:
	case wire.Result_RETRYABLE:
		err = errors.New("receiver reported a temporary failure")
	case wire.Result_PERMANENT:
		err = consumererror.NewPermanent(errors.New("receiver rejected telemetry"))
	case wire.Result_RESULT_UNSPECIFIED:
		fallthrough
	default:
		return nil, status.Error(codes.InvalidArgument, "unknown result")
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	a := r.active[req.AttemptId]
	if a == nil || !a.claimed || a.ctx.Err() != nil {
		return nil, status.Error(codes.NotFound, "attempt unavailable")
	}
	// Removing the claim under mu prevents later cancellation from overwriting err.
	delete(r.active, req.AttemptId)
	a.err = err
	close(a.done)
	return &wire.ReportResultResponse{}, nil
}
