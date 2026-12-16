package laravel

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"go.laravel.com/web"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

func TestHTTPCapturesOnly5xx(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	middleware, err := NewHTTP(collector, nil)
	if err != nil {
		t.Fatal(err)
	}
	request := web.NewRequest(httptest.NewRequest("GET", "/health", nil))
	if response := middleware.Handle(request, func(*web.Request) *web.Response {
		return &web.Response{Status: 200}
	}); response.Status != 200 || store.count != 0 {
		t.Fatalf("200 response captured: status=%d count=%d", response.Status, store.count)
	}
	if response := middleware.Handle(request, func(*web.Request) *web.Response {
		return &web.Response{Status: 500}
	}); response.Status != 500 || store.count != 1 {
		t.Fatalf("500 response not captured: status=%d count=%d", response.Status, store.count)
	}
}

var _ = context.Background
var _ = time.Now
var _ = records.Request{}

func TestHTTPDiagnosticsKeepResponseAndCountFailure(t *testing.T) {
	collector, err := capture.New(&failingRecorder{}, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stages := []string{}
	middleware, err := NewHTTPWithError(collector, nil, func(_ context.Context, diagnostic Diagnostic) {
		stages = append(stages, diagnostic.Stage)
	})
	if err != nil {
		t.Fatal(err)
	}
	request := web.NewRequest(httptest.NewRequest("GET", "/broken", nil))
	response := middleware.Handle(request, func(*web.Request) *web.Response { return &web.Response{Status: 503} })
	if response.Status != 503 || middleware.Status().Failures != 1 || len(stages) != 1 || stages[0] != "http_5xx" {
		t.Fatalf("diagnostics: response=%d status=%+v stages=%v", response.Status, middleware.Status(), stages)
	}
}

func TestHTTPMonitorPanicDoesNotChangeTheHostOutcome(t *testing.T) {
	collector, err := capture.New(&recorder{}, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	middleware, err := NewHTTP(collector, func(context.Context) HTTPIdentity {
		panic("identity adapter failed")
	})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("response", func(t *testing.T) {
		request := web.NewRequest(httptest.NewRequest("GET", "/broken", nil))
		want := &web.Response{Status: 503}
		got := middleware.Handle(request, func(*web.Request) *web.Response { return want })
		if got != want {
			t.Fatalf("response = %p, want %p", got, want)
		}
		if status := middleware.Status(); status.Last.Stage != "http_5xx" || status.Last.Failure != ErrAdapter {
			t.Fatalf("diagnostic = %+v", status)
		}
	})
	t.Run("panic", func(t *testing.T) {
		request := web.NewRequest(httptest.NewRequest("GET", "/panic", nil))
		want := errors.New("host failure")
		defer func() {
			if got := recover(); got != want {
				t.Errorf("recovered %v, want original panic %v", got, want)
			}
			if status := middleware.Status(); status.Last.Stage != "http_panic" || status.Last.Failure != ErrAdapter {
				t.Errorf("diagnostic = %+v", status)
			}
		}()
		middleware.Handle(request, func(*web.Request) *web.Response { panic(want) })
	})
}
