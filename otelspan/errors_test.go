package otelspan

import (
	"context"
	"testing"

	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"gitee.com/charsen/moo-monitor-go/capture"
)

type errorReport struct {
	err     error
	options capture.Options
}

type errorReporter struct {
	reports []errorReport
}

func (r *errorReporter) Capture(_ context.Context, err error, options capture.Options) (string, error) {
	r.reports = append(r.reports, errorReport{err: err, options: options})
	return "hash", nil
}

func TestErrorProcessorCapturesFailedClientSpan(t *testing.T) {
	reporter := &errorReporter{}
	processor, err := NewErrorProcessor(reporter, nil)
	if err != nil {
		t.Fatal(err)
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor))
	_, span := provider.Tracer("test").Start(context.Background(), "POST https://api.example", trace.WithSpanKind(trace.SpanKindClient))
	span.SetAttributes(
		attribute.String("http.request.method", "POST"),
		attribute.Int64("http.response.status_code", 502),
		attribute.String("error.type", "http"),
	)
	span.SetStatus(codes.Error, "upstream failed")
	span.End()
	if err := processor.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}

	if len(reporter.reports) != 1 {
		t.Fatalf("reports = %d", len(reporter.reports))
	}
	report := reporter.reports[0]
	if report.err.Error() != "upstream failed" {
		t.Fatalf("error = %v", report.err)
	}
	if report.options.Source != "otel_span" {
		t.Fatalf("source = %q", report.options.Source)
	}
	if report.options.Frames == nil || len(report.options.Frames) != 0 {
		t.Fatalf("frames = %#v", report.options.Frames)
	}
	if report.options.Meta["http.response.status_code"] != int64(502) {
		t.Fatalf("meta = %#v", report.options.Meta)
	}
}

func TestErrorProcessorSkipsServerSpans(t *testing.T) {
	reporter := &errorReporter{}
	processor, err := NewErrorProcessor(reporter, nil)
	if err != nil {
		t.Fatal(err)
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor))
	_, span := provider.Tracer("test").Start(context.Background(), "GET /admin", trace.WithSpanKind(trace.SpanKindServer))
	span.SetStatus(codes.Error, "server error")
	span.End()
	if err := processor.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if len(reporter.reports) != 0 {
		t.Fatalf("server span was captured: %#v", reporter.reports)
	}
}
