package capture

import (
	"context"
	"errors"
	"testing"
	"time"

	"go.opentelemetry.io/otel/trace"

	"gitee.com/charsen/moo-monitor-go/records"
)

type traceRecorder struct {
	snapshot records.Snapshot
}

func (r *traceRecorder) Record(_ context.Context, snapshot records.Snapshot, _ time.Time) (string, error) {
	r.snapshot = snapshot
	return "trace-record", nil
}

func (r *traceRecorder) TagSource(context.Context, string, string, map[string]any, time.Time) (bool, error) {
	return true, nil
}

func TestCaptureAddsActiveSpanIdentity(t *testing.T) {
	recorder := &traceRecorder{}
	collector, err := New(recorder, Config{Env: "testing", Project: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID:    trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36},
		SpanID:     trace.SpanID{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7},
		TraceFlags: trace.FlagsSampled,
		Remote:     true,
	})
	ctx := trace.ContextWithSpanContext(context.Background(), spanContext)
	if _, err := collector.Capture(ctx, errors.New("boom"), Options{}); err != nil {
		t.Fatal(err)
	}
	if got := recorder.snapshot.Meta["trace_id"]; got != "4bf92f3577b34da6a3ce929d0e0e4736" {
		t.Fatalf("trace_id = %v", got)
	}
	if got := recorder.snapshot.Meta["span_id"]; got != "00f067aa0ba902b7" {
		t.Fatalf("span_id = %v", got)
	}
	if got := recorder.snapshot.Meta["trace_sampled"]; got != true {
		t.Fatalf("trace_sampled = %v", got)
	}
}

func TestCaptureWithoutSpanLeavesMetaUntouched(t *testing.T) {
	recorder := &traceRecorder{}
	collector, err := New(recorder, Config{Env: "testing", Project: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := collector.Capture(context.Background(), errors.New("boom"), Options{}); err != nil {
		t.Fatal(err)
	}
	if _, exists := recorder.snapshot.Meta["trace_id"]; exists {
		t.Fatal("trace_id must not appear without an active span")
	}
}

func TestCaptureKeepsExplicitTraceID(t *testing.T) {
	recorder := &traceRecorder{}
	collector, err := New(recorder, Config{Env: "testing", Project: "fixture"})
	if err != nil {
		t.Fatal(err)
	}
	spanContext := trace.NewSpanContext(trace.SpanContextConfig{
		TraceID: trace.TraceID{0x4b, 0xf9, 0x2f, 0x35, 0x77, 0xb3, 0x4d, 0xa6, 0xa3, 0xce, 0x92, 0x9d, 0x0e, 0x0e, 0x47, 0x36},
		SpanID:  trace.SpanID{0x00, 0xf0, 0x67, 0xaa, 0x0b, 0xa9, 0x02, 0xb7},
	})
	ctx := trace.ContextWithSpanContext(context.Background(), spanContext)
	if _, err := collector.Capture(ctx, errors.New("boom"), Options{Meta: map[string]any{"trace_id": "explicit", "span_id": "explicit-span"}}); err != nil {
		t.Fatal(err)
	}
	if got := recorder.snapshot.Meta["trace_id"]; got != "explicit" {
		t.Fatalf("explicit trace_id overwritten: %v", got)
	}
	if got := recorder.snapshot.Meta["span_id"]; got != "explicit-span" {
		t.Fatalf("explicit span_id overwritten: %v", got)
	}
}
