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
			scope, scopeErr := capture.NewEventScope(1)
			if scopeErr == nil {
				defer scope.Close()
				options.Scope = scope
				options.EventID = "scheduled:" + name
			}
		}
		if _, err := h.collector.Capture(capture.InternalContext(ctx), failure, options); err != nil {
			h.diagnose(ctx, Diagnostic{Stage: "schedule_exit", Failure: ErrCapture})
		}
		return failure
	}
}
