package laravel

import (
	"log/slog"

	laravel "go.laravel.com"

	"gitee.com/charsen/moo-monitor-go/capture"
)

// Package installs the monitor log handler and HTTP middleware through the
// standard Laravel package lifecycle. The Host supplies a lazy collector
// getter because the monitor runtime is created before packages register.
type Package struct {
	collector func() *capture.Collector
}

func NewPackage(collector func() *capture.Collector) *Package {
	return &Package{collector: collector}
}

func (p *Package) Register(app *laravel.Registrar) error {
	app.LogHandler(func(next slog.Handler) slog.Handler {
		if p == nil || p.collector == nil {
			return next
		}
		collector := p.collector()
		if collector == nil {
			return next
		}
		handler, err := NewHandler(collector, next, nil)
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
		http, err := NewHTTP(collector, nil)
		if err != nil {
			return
		}
		m.API.Append(http)
		m.Web.Append(http)
	})
	return nil
}
