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

func TestPackageCapturesNativeFailureOnceWhenRespondReplacesResponse(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{NewPackage(func() *capture.Collector { return collector })},
		Errors: web.Errors{Respond: func(_ *web.Request, res *web.Response, _ error) *web.Response {
			return web.JSON(map[string]string{"message": "formatted"}).WithStatus(res.Status)
		}},
		Routes: laravel.Routes{API: func(router *routing.Router, _ *config.Config) {
			router.Get("/replaced-failure", func(*web.Request) *web.Response {
				return web.Fail(errors.New("native handler failed"))
			})
		}},
	})
	client.Get("/api/replaced-failure").AssertStatus(500).AssertJSONPath("message", "formatted")
	if store.count != 1 || store.last.Meta["http_status"] != nil {
		t.Fatalf("capture count = %d, metadata = %+v", store.count, store.last.Meta)
	}
}

func TestPackageCapturesTrustedProxyClientIP(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Packages: []laravel.Package{NewPackage(func() *capture.Collector { return collector })},
		Middleware: func(m *laravel.Middleware, _ *config.Config) {
			m.TrustedProxies = []string{"*"}
			m.TrustedHeaders = []string{"X-Forwarded-For"}
		},
		Routes: laravel.Routes{API: func(router *routing.Router, _ *config.Config) {
			router.Get("/proxy-failure", func(*web.Request) *web.Response {
				return web.Text("proxy failure").WithStatus(502)
			})
		}},
	})
	client.WithHeader("X-Forwarded-For", "203.0.113.7").Get("/api/proxy-failure").AssertStatus(502)
	if store.count != 1 || store.last.Request.IP == nil || *store.last.Request.IP != "203.0.113.7" {
		t.Fatalf("capture count = %d, ip = %v", store.count, store.last.Request.IP)
	}
}
