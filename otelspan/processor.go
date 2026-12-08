// Package otelspan connects OpenTelemetry spans to the monitor's slow-query
// store. It is a generic adapter: the Host supplies its own TracerProvider and
// adds this processor, so the SDK never owns tracing or exporting.
package otelspan

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"

	"gitee.com/charsen/moo-monitor-go/slowquery"
)

// ErrConfiguration reports an unusable processor configuration.
var ErrConfiguration = errors.New("invalid otel span processor configuration")

// Reporter receives accepted slow queries. buffer.SlowBuffer implements it.
type Reporter interface {
	ReportSlowQuery(context.Context, slowquery.Input, time.Time) (string, bool, error)
}

// Config configures a bounded, non-blocking processor.
type Config struct {
	Builder  *slowquery.Builder
	Reporter Reporter
	// Queue is the number of pending spans kept before samples are dropped.
	Queue int
	// Timeout bounds one store write so a stalled disk cannot hold the worker forever.
	Timeout time.Duration
	Logger  *slog.Logger
	Clock   func() time.Time
}

type Processor struct {
	builder  *slowquery.Builder
	reporter Reporter
	logger   *slog.Logger
	clock    func() time.Time
	timeout  time.Duration

	queue    chan slowquery.Input
	stop     chan struct{}
	done     chan struct{}
	closed   bool
	mu       sync.RWMutex
	once     sync.Once
	dropOnce sync.Once
	drops    atomic.Uint64

	flushMu sync.Mutex
	pending int
	idle    chan struct{}
}

// NewSlowQueryProcessor builds a processor that turns ended database spans into
// slow-query samples. Accept filters the threshold and invalid SQL before a
// sample enters the queue.
func NewSlowQueryProcessor(config Config) (*Processor, error) {
	if config.Builder == nil || config.Reporter == nil {
		return nil, ErrConfiguration
	}
	queue := config.Queue
	if queue <= 0 {
		queue = 1024
	}
	timeout := config.Timeout
	if timeout <= 0 {
		timeout = 2 * time.Second
	}
	if config.Logger == nil {
		config.Logger = slog.Default()
	}
	if config.Clock == nil {
		config.Clock = time.Now
	}
	processor := &Processor{
		builder: config.Builder, reporter: config.Reporter, logger: config.Logger,
		clock: config.Clock, timeout: timeout,
		queue: make(chan slowquery.Input, queue), stop: make(chan struct{}), done: make(chan struct{}),
	}
	go processor.run()
	return processor, nil
}

// OnStart implements sdktrace.SpanProcessor.
func (*Processor) OnStart(context.Context, sdktrace.ReadWriteSpan) {}

// OnEnd implements sdktrace.SpanProcessor. It only reads attributes that
// Laravel Go already sanitized and never touches the request goroutine beyond
// a non-blocking queue send.
func (p *Processor) OnEnd(span sdktrace.ReadOnlySpan) {
	defer func() {
		if value := recover(); value != nil {
			p.logger.Error("monitor slow-query span processing panicked", "panic", value)
		}
	}()
	if span == nil || !span.SpanContext().IsSampled() {
		return
	}
	text, ok := stringAttribute(span, "db.query.text")
	if !ok || text == "" {
		return
	}
	took := float64(span.EndTime().Sub(span.StartTime())) / float64(time.Millisecond)
	if took <= 0 {
		return
	}
	connection, _ := stringAttribute(span, "db.connection.name")
	var connectionPtr *string
	if connection != "" {
		connectionPtr = &connection
	}
	system, _ := stringAttribute(span, "db.system.name")
	operation, _ := stringAttribute(span, "db.operation.name")
	collection, _ := stringAttribute(span, "db.collection.name")
	input := slowquery.Input{
		Raw: text, TookMillis: took, File: "", Line: 0, Connection: connectionPtr,
		TraceID: span.SpanContext().TraceID().String(),
		SpanID:  span.SpanContext().SpanID().String(),
		System:  system, Operation: operation, Collection: collection,
	}
	accepted, err := p.builder.Accept(input)
	if err != nil || !accepted {
		return
	}
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return
	}
	p.flushMu.Lock()
	select {
	case p.queue <- input:
		if p.pending == 0 {
			p.idle = make(chan struct{})
		}
		p.pending++
	default:
		p.drops.Add(1)
		p.dropOnce.Do(func() {
			p.logger.Warn("monitor slow-query queue full; dropping samples", "queue", cap(p.queue))
		})
	}
	p.flushMu.Unlock()
}

// Flush waits until every sample queued before the call has been written, or
// ctx expires. It is bounded by the reporter timeout of each queued sample.
func (p *Processor) Flush(ctx context.Context) error {
	for {
		p.flushMu.Lock()
		if p.pending == 0 {
			p.flushMu.Unlock()

			return nil
		}
		idle := p.idle
		p.flushMu.Unlock()
		select {
		case <-idle:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (p *Processor) finish() {
	p.flushMu.Lock()
	p.pending--
	if p.pending == 0 {
		close(p.idle)
		p.idle = nil
	}
	p.flushMu.Unlock()
}

// Dropped reports samples dropped because the queue was full.
func (p *Processor) Dropped() uint64 { return p.drops.Load() }

// Shutdown stops accepting samples, drains what is queued within ctx, and
// returns the context error when the drain cannot finish in time.
func (p *Processor) Shutdown(ctx context.Context) error {
	p.once.Do(func() {
		p.mu.Lock()
		p.closed = true
		close(p.stop)
		p.mu.Unlock()
	})
	select {
	case <-p.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// ForceFlush mirrors Flush for the OpenTelemetry SpanProcessor contract.
func (p *Processor) ForceFlush(ctx context.Context) error { return p.Flush(ctx) }

func (p *Processor) run() {
	defer close(p.done)
	for {
		select {
		case input := <-p.queue:
			p.report(input)
			p.finish()
		case <-p.stop:
			for {
				select {
				case input := <-p.queue:
					p.report(input)
					p.finish()
				default:
					return
				}
			}
		}
	}
}

func (p *Processor) report(input slowquery.Input) {
	defer func() {
		if value := recover(); value != nil {
			p.logger.Error("monitor slow-query reporting panicked", "panic", value)
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), p.timeout)
	defer cancel()
	if _, _, err := p.reporter.ReportSlowQuery(ctx, input, p.clock()); err != nil {
		p.logger.Warn("monitor slow-query span report failed", "error", err)
	}
}

func stringAttribute(span sdktrace.ReadOnlySpan, key string) (string, bool) {
	for _, item := range span.Attributes() {
		if item.Key == attribute.Key(key) {
			return item.Value.AsString(), true
		}
	}
	return "", false
}
