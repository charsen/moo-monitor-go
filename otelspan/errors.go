package otelspan

import (
	"context"
	"fmt"
	"log/slog"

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

// ErrorProcessor turns failed non-server spans into runtime records. HTTP
// server 5xx responses stay with the HTTP middleware so a request is not
// recorded twice; queued jobs, commands, HTTP clients, DB and cache failures
// gain the coverage the middleware cannot see.
type ErrorProcessor struct {
	reporter ErrorReporter
	logger   *slog.Logger
}

func NewErrorProcessor(reporter ErrorReporter, logger *slog.Logger) (*ErrorProcessor, error) {
	if reporter == nil {
		return nil, ErrConfiguration
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &ErrorProcessor{reporter: reporter, logger: logger}, nil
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
	ctx := trace.ContextWithSpanContext(context.Background(), span.SpanContext())
	if _, err := p.reporter.Capture(ctx, SpanError{Name: span.Name(), Description: description}, capture.Options{
		Source: "otel_span",
		Meta:   meta,
		// An ended span has no stack; an explicit empty slice prevents capture
		// from filling in the worker's own caller frames.
		Frames: []records.Frame{},
	}); err != nil {
		p.logger.Warn("monitor span error capture failed", "error", err)
	}
}

func (*ErrorProcessor) Shutdown(context.Context) error   { return nil }
func (*ErrorProcessor) ForceFlush(context.Context) error { return nil }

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
