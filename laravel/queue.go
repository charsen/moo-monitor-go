package laravel

import (
	"context"
	"fmt"

	"go.laravel.com/queue"

	"gitee.com/charsen/moo-monitor-go/capture"
)

func attemptOf(ctx context.Context) (attempt *queue.Attempt) {
	defer func() {
		if recover() != nil {
			attempt = nil
		}
	}()
	return queue.AttemptOf(ctx)
}

// QueueMiddleware captures a failed job attempt through the framework-neutral
// collector. The original job error is always returned to Laravel's worker.
func (h *Handler) QueueMiddleware() queue.Middleware {
	return func(ctx context.Context, next func(context.Context) error) error {
		failure := next(ctx)
		if failure == nil || capture.IsInternal(ctx) {
			return failure
		}
		options := capture.Options{Source: "queue_failed", Meta: map[string]any{}}
		if attempt := attemptOf(ctx); attempt != nil {
			options.EventID = fmt.Sprintf("queue:%s:%d", attempt.ID(), attempt.Number())
			options.Meta["connection"] = attempt.Connection()
			options.Meta["queue"] = attempt.Queue()
			options.Meta["job_name"] = attempt.Name()
			options.Meta["attempts"] = int64(attempt.Number())
		}
		if _, err := h.collector.Capture(capture.InternalContext(ctx), failure, options); err != nil {
			h.diagnose(ctx, Diagnostic{Stage: "queue_failed", Failure: ErrCapture})
		}
		return failure
	}
}
