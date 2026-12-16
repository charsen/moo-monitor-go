package laravel

import (
	"context"

	"gitee.com/charsen/moo-monitor-go/capture"
)

// Scheduled wraps a Laravel schedule callback. The original error is returned
// unchanged; a failed callback is recorded once with its stable schedule name.
func (h *Handler) Scheduled(name string, callback func(context.Context) error) func(context.Context) error {
	if callback == nil {
		return nil
	}
	return func(ctx context.Context) error {
		failure := callback(ctx)
		if failure == nil || capture.IsInternal(ctx) {
			return failure
		}
		options := capture.Options{Source: "schedule_exit", Meta: map[string]any{"command": name}}
		if name != "" {
			options.EventID = "scheduled:" + name
		}
		h.captureBackgroundFailure(ctx, failure, options)
		return failure
	}
}

// A Laravel job attempt or scheduled invocation owns its event identity.
// Keep its one-event scope local to capture, independent of any caller scope.
func (h *Handler) captureBackgroundFailure(ctx context.Context, failure error, options capture.Options) {
	if options.EventID != "" {
		scope, err := capture.NewEventScope(1)
		if err != nil {
			h.diagnose(ctx, Diagnostic{Stage: options.Source, Failure: ErrCapture})
			return
		}
		defer scope.Close()
		options.Scope = scope
	}
	if _, err := h.collector.Capture(capture.InternalContext(ctx), failure, options); err != nil {
		h.diagnose(ctx, Diagnostic{Stage: options.Source, Failure: ErrCapture})
	}
}
