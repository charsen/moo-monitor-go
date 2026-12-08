package otelspan

import (
	"context"
	"sync"
	"testing"
	"time"

	"go.opentelemetry.io/otel/attribute"
	sdktrace "go.opentelemetry.io/otel/sdk/trace"
	"go.opentelemetry.io/otel/trace"

	"gitee.com/charsen/moo-monitor-go/slowquery"
)

type recordingReporter struct {
	inputs chan slowquery.Input
}

func (r *recordingReporter) ReportSlowQuery(_ context.Context, input slowquery.Input, _ time.Time) (string, bool, error) {
	r.inputs <- input
	return "hash", true, nil
}

func TestProcessorFeedsSlowQueryFromDatabaseSpan(t *testing.T) {
	threshold := 1.0
	builder, err := slowquery.New(slowquery.Config{Enabled: true, ThresholdMillis: &threshold, Env: "testing", Project: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	reporter := &recordingReporter{inputs: make(chan slowquery.Input, 1)}
	processor, err := NewSlowQueryProcessor(Config{Builder: builder, Reporter: reporter})
	if err != nil {
		t.Fatal(err)
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor))
	tracer := provider.Tracer("test")
	start := time.Now().Add(-10 * time.Millisecond)
	_, span := tracer.Start(context.Background(), "select foods", trace.WithTimestamp(start))
	span.SetAttributes(
		attribute.String("db.query.text", "select * from foods where id=?"),
		attribute.String("db.system.name", "sqlite"),
		attribute.String("db.operation.name", "SELECT"),
		attribute.String("db.collection.name", "foods"),
		attribute.String("db.connection.name", "default"),
	)
	span.End()
	select {
	case input := <-reporter.inputs:
		if input.Raw != "select * from foods where id=?" || input.TookMillis < 1 {
			t.Fatalf("unexpected input: %+v", input)
		}
		if input.Connection == nil || *input.Connection != "default" {
			t.Fatalf("connection = %v", input.Connection)
		}
		if input.TraceID == "" || input.SpanID == "" {
			t.Fatalf("missing trace identity: %+v", input)
		}
		if input.System != "sqlite" || input.Operation != "SELECT" || input.Collection != "foods" {
			t.Fatalf("db attributes = %+v", input)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("processor did not report the database span")
	}
	if err := processor.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
func TestProcessorIgnoresUnsampledSpans(t *testing.T) {
	builder, err := slowquery.New(slowquery.Config{Enabled: true, Env: "testing", Project: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	reporter := &recordingReporter{inputs: make(chan slowquery.Input, 1)}
	processor, err := NewSlowQueryProcessor(Config{Builder: builder, Reporter: reporter})
	if err != nil {
		t.Fatal(err)
	}
	provider := sdktrace.NewTracerProvider(
		sdktrace.WithSampler(sdktrace.NeverSample()),
		sdktrace.WithSpanProcessor(processor),
	)
	_, span := provider.Tracer("test").Start(context.Background(), "select foods")
	span.SetAttributes(attribute.String("db.query.text", "select * from foods"))
	span.End()
	select {
	case input := <-reporter.inputs:
		t.Fatalf("unsampled span was reported: %+v", input)
	case <-time.After(100 * time.Millisecond):
	}
	_ = processor.Shutdown(context.Background())
}

type blockingReporter struct {
	entered chan struct{}
	release chan struct{}
	once    sync.Once
}

func (r *blockingReporter) ReportSlowQuery(context.Context, slowquery.Input, time.Time) (string, bool, error) {
	r.once.Do(func() { close(r.entered) })
	<-r.release
	return "hash", true, nil
}

func TestFlushWaitsForQueuedSample(t *testing.T) {
	threshold := 1.0
	builder, err := slowquery.New(slowquery.Config{Enabled: true, ThresholdMillis: &threshold, Env: "testing", Project: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	reporter := &blockingReporter{entered: make(chan struct{}), release: make(chan struct{})}
	processor, err := NewSlowQueryProcessor(Config{Builder: builder, Reporter: reporter})
	if err != nil {
		t.Fatal(err)
	}
	provider := sdktrace.NewTracerProvider(sdktrace.WithSpanProcessor(processor))
	_, span := provider.Tracer("test").Start(context.Background(), "select foods", trace.WithTimestamp(time.Now().Add(-10*time.Millisecond)))
	span.SetAttributes(attribute.String("db.query.text", "select * from foods"))
	span.End()
	select {
	case <-reporter.entered:
	case <-time.After(time.Second):
		t.Fatal("reporter was not called")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	if err := processor.Flush(ctx); err == nil {
		t.Fatal("flush should wait for the blocked reporter")
	}
	close(reporter.release)
	if err := processor.Flush(context.Background()); err != nil {
		t.Fatal(err)
	}
	if err := processor.Shutdown(context.Background()); err != nil {
		t.Fatal(err)
	}
}
