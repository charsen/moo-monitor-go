package laravel

import (
	"context"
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
