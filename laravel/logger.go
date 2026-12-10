// Package laravel adapts moo-monitor-go to Laravel Go's standard slog pipeline.
// Laravel Go builds its logger on log/slog, so no framework log contracts are
// needed: this handler wraps the application's existing handler and captures
// only reportable errors/messages through the framework-neutral collector.
package laravel

import (
	"context"
	"errors"
	"log/slog"
	"math"
	"sync"
	"time"
	"unicode/utf8"

	"go.laravel.com/log"
	"go.laravel.com/web"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

const (
	EventIDKey   = "moo_monitor_event_id"
	ExceptionKey = "moo_monitor_exception"
	FramesKey    = "moo_monitor_frames"
)

// Context log values are display metadata only. Bound their count and value
// size before they reach the record builder, which applies masking again.
const (
	maxContextAttrs       = 32
	maxContextStringChars = 500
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

type handlerState struct {
	mu     sync.Mutex
	status Status
}

// handlerAttr remembers the group path active when WithAttrs received an
// attribute, so capture never treats a grouped key as a top-level moo control
// key while the delegate still renders normal slog group semantics.
type handlerAttr struct {
	groups []string
	attr   slog.Attr
}

type Handler struct {
	collector *capture.Collector
	delegate  slog.Handler
	onError   OnError
	state     *handlerState
	attrs     []handlerAttr
	groups    []string
}

func NewHandler(collector *capture.Collector, delegate slog.Handler, onError OnError) (*Handler, error) {
	if collector == nil {
		return nil, capture.ErrCaptureInput
	}
	return &Handler{collector: collector, delegate: delegate, onError: onError, state: &handlerState{}}, nil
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
	err := h.capture(ctx, record)
	if state := captureFor(ctx); state != nil {
		state.lastLog.Store(&capturedLog{message: record.Message, ok: err == nil})
	}
	if err != nil {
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
	mergeContextMeta(options.Meta, ctx)
	options.Scope, options.EventID = capture.EventFromContext(ctx)
	var event error
	applyAttr := func(attr slog.Attr) bool {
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
	}
	for _, stored := range h.attrs {
		if len(stored.groups) == 0 {
			applyAttr(stored.attr)
		}
	}
	record.Attrs(applyAttr)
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

func (h *Handler) WithAttrs(attrs []slog.Attr) slog.Handler {
	if h == nil || len(attrs) == 0 {
		return h
	}
	derived := &Handler{
		collector: h.collector,
		delegate:  h.delegate,
		onError:   h.onError,
		state:     h.state,
		attrs:     append([]handlerAttr{}, h.attrs...),
		groups:    append([]string{}, h.groups...),
	}
	for _, attr := range attrs {
		derived.attrs = append(derived.attrs, handlerAttr{groups: append([]string{}, h.groups...), attr: attr})
	}
	if h.delegate != nil {
		derived.delegate = h.delegate.WithAttrs(attrs)
	}
	return derived
}

func (h *Handler) WithGroup(name string) slog.Handler {
	if h == nil || name == "" {
		return h
	}
	derived := &Handler{
		collector: h.collector,
		delegate:  h.delegate,
		onError:   h.onError,
		state:     h.state,
		attrs:     append([]handlerAttr{}, h.attrs...),
		groups:    append(append([]string{}, h.groups...), name),
	}
	if h.delegate != nil {
		derived.delegate = h.delegate.WithGroup(name)
	}
	return derived
}

func (h *Handler) diagnose(ctx context.Context, diagnostic Diagnostic) {
	reportDiagnostic(h.state, h.onError, ctx, diagnostic)
}

func (h *Handler) Status() Status {
	return readStatus(h.state)
}

// reportDiagnostic is the single bounded observation path shared by the log,
// HTTP, queue and schedule adapters. It never changes Host business results.
func reportDiagnostic(state *handlerState, onError OnError, ctx context.Context, diagnostic Diagnostic) {
	internal := capture.InternalContext(ctx)
	if onError != nil {
		func() {
			defer func() {
				if recover() != nil {
					diagnostic.ObserverFailed = true
				}
			}()
			onError(internal, diagnostic)
		}()
	}
	if state == nil {
		return
	}
	state.mu.Lock()
	state.status.Failures++
	state.status.Last = diagnostic
	state.mu.Unlock()
}

func readStatus(state *handlerState) Status {
	if state == nil {
		return Status{}
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.status
}

// mergeContextMeta copies Laravel Go log.With values into capture metadata.
// The built-in web.LogHandler sits inside this adapter, so its context
// attributes never reach the slog.Record seen here. Explicit capture keys and
// reserved identity keys win; group values and unsupported kinds are skipped.
func mergeContextMeta(meta map[string]any, ctx context.Context) {
	if ctx == nil || meta == nil {
		return
	}
	// request_id belongs to every request, even when no log.With attributes
	// were attached; do not let the empty-attrs fast path drop it.
	if requestID := web.RequestID(ctx); requestID != "" {
		if _, exists := meta["request_id"]; !exists {
			meta["request_id"] = truncateMetaString(requestID)
		}
	}
	attrs := log.Attrs(ctx)
	if len(attrs) == 0 {
		return
	}
	for _, attr := range attrs[:min(len(attrs), maxContextAttrs)] {
		if attr.Key == "" || reservedMetaKey(attr.Key) {
			continue
		}
		if _, exists := meta[attr.Key]; exists {
			continue
		}
		if value, ok := contextAttrValue(attr.Value); ok {
			meta[attr.Key] = value
		}
	}
}

func reservedMetaKey(key string) bool {
	switch key {
	case EventIDKey, ExceptionKey, FramesKey, "log_level", "log_message", "request_id", "trace_id", "span_id", "trace_sampled", "source", "sources":
		return true
	}
	return false
}

func contextAttrValue(value slog.Value) (any, bool) {
	switch value.Kind() {
	case slog.KindString:
		return truncateMetaString(value.String()), true
	case slog.KindInt64:
		return value.Int64(), true
	case slog.KindUint64:
		unsigned := value.Uint64()
		if unsigned > math.MaxInt64 {
			return nil, false
		}
		return int64(unsigned), true
	case slog.KindBool:
		return value.Bool(), true
	case slog.KindFloat64:
		number := value.Float64()
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return nil, false
		}
		return number, true
	case slog.KindDuration:
		return value.Duration().String(), true
	case slog.KindTime:
		return value.Time().Format(time.RFC3339Nano), true
	case slog.KindAny:
		switch item := value.Any().(type) {
		case string:
			return truncateMetaString(item), true
		case int:
			return int64(item), true
		case int64:
			return item, true
		case bool:
			return item, true
		case float64:
			if math.IsNaN(item) || math.IsInf(item, 0) {
				return nil, false
			}
			return item, true
		}
	}
	return nil, false
}

func truncateMetaString(value string) string {
	if utf8.RuneCountInString(value) <= maxContextStringChars {
		return value
	}
	return string([]rune(value)[:maxContextStringChars])
}
