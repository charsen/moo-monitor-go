package laravel

import (
	"context"
	"errors"
	"fmt"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/config"
	"go.laravel.com/laraveltest"
	"go.laravel.com/routing"
	"go.laravel.com/web"

	"gitee.com/charsen/moo-monitor-go/capture"
)

func TestPackageImplementsLaravelPackage(t *testing.T) {
	var _ laravel.Package = NewPackage(nil)
}

func TestPackageCapturesLaravelHTTPStatusAndRequestID(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{NewPackage(func() *capture.Collector { return collector })},
		Routes: laravel.Routes{
			API: func(router *routing.Router, _ *config.Config) {
				router.Get("/monitor-test", func(*web.Request) *web.Response {
					return web.Text("test upstream deadline").WithStatus(504)
				})
			},
		},
	})
	response := client.Get("/api/monitor-test").AssertStatus(504).AssertSee("test upstream deadline")
	id := response.Header.Get(web.RequestIDHeader)
	if store.count != 1 || id == "" || store.last.Meta["request_id"] != id ||
		fmt.Sprint(store.last.Meta["http_status"]) != "504" {
		t.Fatalf("capture count = %d, response ID = %q, metadata = %+v", store.count, id, store.last.Meta)
	}
}

func TestPackageCapturesBareHTTPFailure(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{NewPackage(func() *capture.Collector { return collector })},
		Routes: laravel.Routes{
			Bare: func(router *routing.Router, _ *config.Config) {
				router.Get("/bare-failure", func(*web.Request) *web.Response {
					return web.Text("bare failure").WithStatus(500)
				})
			},
		},
	})
	client.Get("/bare-failure").AssertStatus(500).AssertSee("bare failure")
	if store.count != 1 {
		t.Fatalf("capture count = %d, want 1", store.count)
	}
}

func TestPackageIdentityReachesCapturedRequest(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pkg := NewPackage(func() *capture.Collector { return collector }).
		WithIdentity(func(context.Context) HTTPIdentity {
			return HTTPIdentity{ID: "42", Name: "tester", Guard: "admin"}
		})
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{pkg},
		Routes: laravel.Routes{
			API: func(router *routing.Router, _ *config.Config) {
				router.Get("/monitor-identity", func(*web.Request) *web.Response {
					return web.Text("boom").WithStatus(500)
				})
			},
		},
	})
	client.Get("/api/monitor-identity").AssertStatus(500)
	if store.last.Request.UserID == nil || *store.last.Request.UserID != "42" ||
		store.last.Request.UserName == nil || *store.last.Request.UserName != "tester" ||
		store.last.Request.Guard == nil || *store.last.Request.Guard != "admin" {
		t.Fatalf("captured identity = %+v", store.last.Request)
	}
}

func TestPackageCapturesNativeFailureOnce(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{NewPackage(func() *capture.Collector { return collector })},
		Routes: laravel.Routes{API: func(router *routing.Router, _ *config.Config) {
			router.Get("/native-failure", func(req *web.Request) *web.Response {
				req.Report(errors.New("separate reported error"))
				return web.Fail(errors.New("native handler failed"))
			})
			router.Get("/native-panic", func(*web.Request) *web.Response {
				panic("native panic")
			})
		}},
	})
	client.Get("/api/native-failure").AssertStatus(500)
	if store.count != 2 {
		t.Fatalf("capture count = %d, want one record for each reported cause", store.count)
	}
	client.Get("/api/native-panic").AssertStatus(500)
	if store.count != 3 {
		t.Fatalf("capture count = %d, want one additional record for the panic", store.count)
	}
}
