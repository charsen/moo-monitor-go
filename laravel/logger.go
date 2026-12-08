// Package laravel adapts moo-monitor-go to Laravel Go's standard slog pipeline.
// Laravel Go builds its logger on log/slog, so no framework log contracts are
// needed: this handler wraps the application's existing handler and captures
// only reportable errors/messages through the framework-neutral collector.
package laravel

import (
	"context"
	"errors"
	"log/slog"
	"sync"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

const (
	EventIDKey   = "moo_monitor_event_id"
	ExceptionKey = "moo_monitor_exception"
	FramesKey    = "moo_monitor_frames"
)

var (
	ErrDelegate = errors.New("delegate log handler failed")
	ErrAdapter  = errors.New("runtime log capture adapter panicked")
	ErrCapture  = errors.New("runtime log capture failed")
)

type Diagnostic struct {
	Stage          string
	Failure        error
	ObserverFailed bool
}

type Status struct {
	Failures uint64
	Last     Diagnostic
}

type OnError func(context.Context, Diagnostic)

type Handler struct {
	collector *capture.Collector
	delegate  slog.Handler
	onError   OnError
	mu        sync.Mutex
	status    Status
}

func NewHandler(collector *capture.Collector, delegate slog.Handler, onError OnError) (*Handler, error) {
	if collector == nil {
		return nil, capture.ErrCaptureInput
	}
	return &Handler{collector: collector, delegate: delegate, onError: onError}, nil
}

func (h *Handler) Enabled(ctx context.Context, level slog.Level) bool {
	return level >= slog.LevelError || (h.delegate != nil && h.delegate.Enabled(ctx, level))
}

func (h *Handler) Handle(ctx context.Context, record slog.Record) error {
	var native error
	if h.delegate != nil && h.delegate.Enabled(ctx, record.Level) {
		native = h.delegate.Handle(ctx, record)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if capture.IsInternal(ctx) {
		return native
	}
	if native != nil {
		h.diagnose(ctx, Diagnostic{Stage: "delegate", Failure: ErrDelegate})
	}
	if record.Level < slog.LevelError {
		return native
	}
	if err := h.capture(ctx, record); err != nil {
		h.diagnose(ctx, Diagnostic{Stage: "capture", Failure: ErrCapture})
	}
	return native
}

func (h *Handler) capture(ctx context.Context, record slog.Record) (failure error) {
	defer func() {
		if recover() != nil {
			failure = ErrAdapter
		}
	}()
	options := capture.Options{
		Source: "log_message",
		Meta:   map[string]any{"log_level": int64(record.Level), "log_message": record.Message},
	}
	options.Scope, options.EventID = capture.EventFromContext(ctx)
	var event error
	record.Attrs(func(attr slog.Attr) bool {
		switch attr.Key {
		case ExceptionKey:
			if err, ok := attr.Value.Any().(error); ok {
				event = err
			}
		case EventIDKey:
			if id, ok := attr.Value.Any().(string); ok {
				options.EventID = id
			}
		case FramesKey:
			if frames, ok := attr.Value.Any().([]records.Frame); ok {
				options.Frames = append([]records.Frame{}, frames[:min(len(frames), 20)]...)
			}
		}
		return true
	})
	if len(options.Frames) == 0 {
		options.Frames = capture.CallerFrames(1, []string{"log/slog.", "log/slog/internal."})
	}
	internal := capture.InternalContext(ctx)
	if event != nil {
		options.Source = "log_context"
		_, failure = h.collector.Capture(internal, event, options)
		return failure
	}
	_, failure = h.collector.LogMessage(internal, record.Message, options)
	return failure
}

func (h *Handler) WithAttrs(_ []slog.Attr) slog.Handler { return h }
func (h *Handler) WithGroup(_ string) slog.Handler      { return h }

func (h *Handler) diagnose(ctx context.Context, diagnostic Diagnostic) {
	internal := capture.InternalContext(ctx)
	if h.onError != nil {
		func() {
			defer func() {
				if recover() != nil {
					diagnostic.ObserverFailed = true
				}
			}()
			h.onError(internal, diagnostic)
		}()
	}
	h.mu.Lock()
	h.status.Failures++
	h.status.Last = diagnostic
	h.mu.Unlock()
}

func (h *Handler) Status() Status {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.status
}
