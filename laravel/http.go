package laravel

import (
	"context"
	"errors"

	"go.laravel.com/web"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

// HTTPIdentity is the optional Host identity snapshot attached to a request.
type HTTPIdentity struct {
	ID, Name, Guard string
}

// HTTP captures unmatched 5xx responses after the Laravel handler runs. It is
// a middleware, not a global hook: the Host appends it to the API/web stack.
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

func (h *HTTP) Handle(req *web.Request, next web.Next) (response *web.Response) {
	defer func() {
		if value := recover(); value != nil {
			h.capturePanic(req, value)
			panic(value)
		}
	}()
	response = next(req)
	if response != nil && response.Status >= 500 {
		h.captureStatus(req, response.Status)
	}
	return response
}

func (h *HTTP) capturePanic(req *web.Request, value any) {
	event, ok := value.(error)
	if !ok {
		event = errors.New("HTTP panic")
	}
	if _, err := h.collector.Capture(req.Context(), event, h.options(req, "http_panic", 500)); err != nil {
		h.diagnose(req.Context(), Diagnostic{Stage: "http_panic", Failure: ErrCapture})
	}
}

func (h *HTTP) captureStatus(req *web.Request, status int) {
	event := errors.New("HTTP response status " + statusText(status))
	if _, err := h.collector.Capture(req.Context(), event, h.options(req, "http_5xx", status)); err != nil {
		h.diagnose(req.Context(), Diagnostic{Stage: "http_5xx", Failure: ErrCapture})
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

func statusText(status int) string {
	switch status {
	case 500:
		return "500"
	case 502:
		return "502"
	case 503:
		return "503"
	default:
		return "5xx"
	}
}
