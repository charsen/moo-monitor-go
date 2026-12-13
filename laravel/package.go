package laravel

import (
	"context"
	"log/slog"

	laravel "go.laravel.com"
	"go.laravel.com/web"

	"gitee.com/charsen/moo-monitor-go/capture"
)

// Package installs the monitor log handler and HTTP middleware through the
// standard Laravel package lifecycle. The Host supplies a lazy collector
// getter because the monitor runtime is created before packages register.
type Package struct {
	collector func() *capture.Collector
	identity  func(context.Context) HTTPIdentity
	onError   OnError
}

func NewPackage(collector func() *capture.Collector) *Package {
	return &Package{collector: collector}
}

// WithError installs the bounded diagnostic observer used by both the log
// handler and the HTTP middleware. Without it the adapter remains functional
// but observation failures are only counted internally.
func (p *Package) WithError(onError OnError) *Package {
	p.onError = onError
	return p
}

// WithIdentity supplies the Host's authenticated request identity to captured
// 5xx records. The callback runs after the handler, so it can read the same
// request context used by the Host's guards.
func (p *Package) WithIdentity(identity func(context.Context) HTTPIdentity) *Package {
	p.identity = identity
	return p
}

func (p *Package) Register(app *laravel.Registrar) error {
	app.Errors(web.Errors{Report: markReportedError, Respond: markRenderedError})
	app.LogHandler(func(next slog.Handler) slog.Handler {
		if p == nil || p.collector == nil {
			return next
		}
		collector := p.collector()
		if collector == nil {
			return next
		}
		handler, err := NewHandler(collector, next, p.onError)
		if err != nil {
			return next
		}
		return handler
	})
	app.Middleware(func(m *laravel.Middleware) {
		if p == nil || p.collector == nil {
			return
		}
		collector := p.collector()
		if collector == nil {
			return
		}
		http, err := NewHTTPWithError(collector, p.identity, p.onError)
		if err != nil {
			return
		}
		// Global middleware also covers Bare routes, which have no API or web
		// stack (webhooks, callbacks). Capture once per request.
		m.Global.Append(http)
	})
	return nil
}
