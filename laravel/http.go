package laravel

import (
	"context"
	"errors"
	"strconv"
	"sync/atomic"

	"go.laravel.com/web"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

// HTTPIdentity is the optional Host identity snapshot attached to a request.
type HTTPIdentity struct {
	ID, Name, Guard string
}

// HTTP captures unmatched 5xx responses and panics in the Laravel middleware
// chain. The package installs it globally so bare routes are included.
type HTTP struct {
	collector *capture.Collector
	identity  func(context.Context) HTTPIdentity
	onError   OnError
	state     *handlerState
}

func NewHTTP(collector *capture.Collector, identity func(context.Context) HTTPIdentity) (*HTTP, error) {
	return NewHTTPWithError(collector, identity, nil)
}

// NewHTTPWithError keeps capture failures observable without changing the
// response returned to Laravel. Consumers that need diagnostics can supply a
// bounded callback; Status() always records the counters.
func NewHTTPWithError(collector *capture.Collector, identity func(context.Context) HTTPIdentity, onError OnError) (*HTTP, error) {
	if collector == nil {
		return nil, capture.ErrCaptureInput
	}
	return &HTTP{collector: collector, identity: identity, onError: onError, state: &handlerState{}}, nil
}

type responseCaptureKey struct{}

type responseCapture struct {
	lastLog  atomic.Pointer[capturedLog]
	reported atomic.Pointer[capturedLog]
	rendered atomic.Bool
}

type capturedLog struct {
	message string
	ok      bool
}

func captureFor(ctx context.Context) *responseCapture {
	if ctx == nil {
		return nil
	}
	state, _ := ctx.Value(responseCaptureKey{}).(*responseCapture)
	return state
}

// Laravel reports an exception after writing its error log. Only a successful
// capture of that log can suppress the fallback for its rendered response.
func markReportedError(ctx context.Context, err error) {
	if state := captureFor(ctx); state != nil {
		last := state.lastLog.Load()
		if last == nil || !last.ok || last.message != err.Error() {
			state.reported.Store(nil)
			return
		}
		state.reported.Store(last)
	}
}

func markRenderedError(req *web.Request, _ *web.Response, err error) *web.Response {
	if state := captureFor(req.Context()); state != nil {
		if logged := state.reported.Load(); logged != nil && logged.message == err.Error() {
			// Remember that the logged error produced the request's error
			// response instead of its pointer: a Host or package Errors.Respond
			// hook may return a replacement response while formatting the same
			// error, which must not trigger the outer middleware's fallback.
			state.rendered.Store(true)
		}
	}
	return nil
}

func (h *HTTP) Handle(req *web.Request, next web.Next) (response *web.Response) {
	state := &responseCapture{}
	req = req.WithContext(context.WithValue(req.Context(), responseCaptureKey{}, state))
	defer func() {
		if value := recover(); value != nil {
			h.capturePanic(req, value)
			panic(value)
		}
	}()
	response = next(req)
	if response != nil && response.Status >= 500 && !state.rendered.Load() {
		h.captureStatus(req, response.Status)
	}
	return response
}

func (h *HTTP) capturePanic(req *web.Request, value any) {
	event, ok := value.(error)
	if !ok {
		event = errors.New("HTTP panic")
	}
	h.captureHTTP(req, event, "http_panic", 500)
}

func (h *HTTP) captureStatus(req *web.Request, status int) {
	event := errors.New("HTTP response status " + strconv.Itoa(status))
	h.captureHTTP(req, event, "http_5xx", status)
}

func (h *HTTP) captureHTTP(req *web.Request, event error, source string, status int) {
	ctx := req.Context()
	// Identity and storage are Host extension points. A panic there must not
	// replace the response or the original panic on its way to Laravel.
	defer func() {
		if recover() != nil {
			h.diagnose(ctx, Diagnostic{Stage: source, Failure: ErrAdapter})
		}
	}()
	if _, err := h.collector.Capture(ctx, event, h.options(req, source, status)); err != nil {
		h.diagnose(ctx, Diagnostic{Stage: source, Failure: ErrCapture})
	}
}

func (h *HTTP) diagnose(ctx context.Context, diagnostic Diagnostic) {
	reportDiagnostic(h.state, h.onError, ctx, diagnostic)
}

func (h *HTTP) Status() Status {
	return readStatus(h.state)
}

func (h *HTTP) options(req *web.Request, source string, status int) capture.Options {
	options := capture.Options{
		Source: source,
		Meta:   map[string]any{"http_status": int64(status)},
		Request: records.Request{
			Method: req.Method,
			URL:    stringPtr(req.URL.Path),
			IP:     stringPtr(req.IP()),
		},
	}
	// Reuse the Laravel request ID and contextual log metadata so the
	// response-only capture can be correlated with application logs.
	mergeContextMeta(options.Meta, req.Context())
	if h.identity != nil {
		identity := h.identity(req.Context())
		options.Request.UserID = stringPtrOrNil(identity.ID)
		options.Request.UserName = stringPtrOrNil(identity.Name)
		options.Request.Guard = stringPtrOrNil(identity.Guard)
	}
	return options
}

func stringPtr(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

func stringPtrOrNil(value string) *string {
	return stringPtr(value)
}
