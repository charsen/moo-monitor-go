package otelspan

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

// ErrorReporter is the capture side of the monitor; *capture.Collector
// implements it. Tests can provide a narrow fake.
type ErrorReporter interface {
	Capture(context.Context, error, capture.Options) (string, error)
}

type errorJob struct {
	ctx     context.Context
	err     error
	options capture.Options
}

// ErrorProcessor turns failed non-server spans into runtime records on a
// bounded worker. HTTP server 5xx responses stay with the HTTP middleware so a
// request is not recorded twice; jobs, commands, HTTP clients, DB and cache
// failures gain the coverage the middleware cannot see.
type ErrorProcessor struct {
	reporter ErrorReporter
	logger   *slog.Logger
	timeout  time.Duration

	queue    chan errorJob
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

func NewErrorProcessor(reporter ErrorReporter, logger *slog.Logger) (*ErrorProcessor, error) {
	if reporter == nil {
		return nil, ErrConfiguration
	}
	if logger == nil {
		logger = slog.Default()
	}
	processor := &ErrorProcessor{
		reporter: reporter, logger: logger, timeout: 2 * time.Second,
		queue: make(chan errorJob, 256), stop: make(chan struct{}), done: make(chan struct{}),
	}
	go processor.run()
	return processor, nil
}

func (*ErrorProcessor) OnStart(context.Context, sdktrace.ReadWriteSpan) {}

func (p *ErrorProcessor) OnEnd(span sdktrace.ReadOnlySpan) {
	defer func() {
		if value := recover(); value != nil {
			p.logger.Error("monitor span error processing panicked", "panic", value)
		}
	}()
	if span == nil || !span.SpanContext().IsSampled() || span.Status().Code != codes.Error {
		return
	}
	if span.SpanKind() == trace.SpanKindServer {
		return
	}
	description := span.Status().Description
	if description == "" {
		description = fmt.Sprintf("span %s failed", span.Name())
	}
	meta := map[string]any{
		"otel.span.name": span.Name(),
		"otel.span.kind": span.SpanKind().String(),
	}
	for _, key := range []string{"error.type", "http.response.status_code", "http.request.method", "db.system.name", "db.operation.name", "messaging.system", "process.exit.code"} {
		if value, ok := spanAttribute(span, key); ok && value != nil {
			meta[key] = value
		}
	}
	p.enqueue(errorJob{
		ctx: trace.ContextWithSpanContext(context.Background(), span.SpanContext()),
		err: SpanError{Name: span.Name(), Description: description},
		options: capture.Options{
			Source: "otel_span",
			Meta:   meta,
			// An ended span has no stack; an explicit empty slice prevents
			// capture from filling in the worker's own caller frames.
			Frames: []records.Frame{},
		},
	})
}

func (p *ErrorProcessor) enqueue(job errorJob) {
	p.mu.RLock()
	defer p.mu.RUnlock()
	if p.closed {
		return
	}
	p.flushMu.Lock()
	select {
	case p.queue <- job:
		if p.pending == 0 {
			p.idle = make(chan struct{})
		}
		p.pending++
	default:
		p.drops.Add(1)
		p.dropOnce.Do(func() {
			p.logger.Warn("monitor failed-span queue full; dropping samples", "queue", cap(p.queue))
		})
	}
	p.flushMu.Unlock()
}

// Dropped reports failed spans dropped because the queue was full.
func (p *ErrorProcessor) Dropped() uint64 { return p.drops.Load() }

// Flush waits until captures queued before the call finish, or ctx expires.
func (p *ErrorProcessor) Flush(ctx context.Context) error {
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

func (p *ErrorProcessor) finish() {
	p.flushMu.Lock()
	p.pending--
	if p.pending == 0 {
		close(p.idle)
		p.idle = nil
	}
	p.flushMu.Unlock()
}

func (p *ErrorProcessor) run() {
	defer close(p.done)
	for {
		select {
		case job := <-p.queue:
			p.capture(job)
			p.finish()
		case <-p.stop:
			for {
				select {
				case job := <-p.queue:
					p.capture(job)
					p.finish()
				default:
					return
				}
			}
		}
	}
}

func (p *ErrorProcessor) capture(job errorJob) {
	defer func() {
		if value := recover(); value != nil {
			p.logger.Error("monitor span error capture panicked", "panic", value)
		}
	}()
	ctx, cancel := context.WithTimeout(job.ctx, p.timeout)
	defer cancel()
	if _, err := p.reporter.Capture(ctx, job.err, job.options); err != nil {
		p.logger.Warn("monitor span error capture failed", "error", err)
	}
}

func (p *ErrorProcessor) Shutdown(ctx context.Context) error {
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

func (p *ErrorProcessor) ForceFlush(ctx context.Context) error { return p.Flush(ctx) }

// SpanError carries the framework's safe span status description.
type SpanError struct {
	Name        string
	Description string
}

func (e SpanError) Error() string { return e.Description }

func spanAttribute(span sdktrace.ReadOnlySpan, key string) (any, bool) {
	for _, item := range span.Attributes() {
		if item.Key == attribute.Key(key) {
			return item.Value.AsInterface(), true
		}
	}
	return nil, false
}
