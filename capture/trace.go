package capture

import (
	"context"

	"go.opentelemetry.io/otel/trace"
)

// withTraceMeta attaches the active OpenTelemetry span identity to a record's
// free-form meta. The monitor does not create spans; it only reads the trace
// context Laravel Go (or another Host) already carries so captured errors and
// log messages can be correlated with the exported trace. Explicit caller keys
// win, and a context without a valid span is left untouched.
func withTraceMeta(ctx context.Context, meta map[string]any) map[string]any {
	span := trace.SpanContextFromContext(ctx)
	if !span.IsValid() {
		return meta
	}
	merged := make(map[string]any, len(meta)+3)
	for key, value := range meta {
		merged[key] = value
	}
	if _, exists := merged["trace_id"]; !exists {
		merged["trace_id"] = span.TraceID().String()
	}
	if _, exists := merged["span_id"]; !exists {
		merged["span_id"] = span.SpanID().String()
	}
	if _, exists := merged["trace_sampled"]; !exists {
		merged["trace_sampled"] = span.IsSampled()
	}

	return merged
}
