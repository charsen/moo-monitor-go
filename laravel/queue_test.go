package laravel

import (
	"context"
	"errors"
	"testing"

	laravel "go.laravel.com"
	"go.laravel.com/laraveltest"
	"go.laravel.com/queue"

	"gitee.com/charsen/moo-monitor-go/capture"
)

func TestQueueMiddlewareCapturesFailure(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	expected := errors.New("job failed")
	if actual := handler.QueueMiddleware()(context.Background(), func(context.Context) error { return expected }); !errors.Is(actual, expected) {
		t.Fatalf("middleware changed error: %v", actual)
	}
	if store.count != 1 {
		t.Fatalf("failure not captured, count=%d", store.count)
	}
}

func TestQueueDiagnosticsKeepOriginalError(t *testing.T) {
	collector, err := capture.New(&failingRecorder{}, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	stages := []string{}
	handler, err := NewHandler(collector, nil, func(_ context.Context, diagnostic Diagnostic) {
		stages = append(stages, diagnostic.Stage)
	})
	if err != nil {
		t.Fatal(err)
	}
	expected := errors.New("job failed")
	if actual := handler.QueueMiddleware()(context.Background(), func(context.Context) error { return expected }); !errors.Is(actual, expected) {
		t.Fatalf("diagnostics changed job error: %v", actual)
	}
	if handler.Status().Failures != 1 || len(stages) != 1 || stages[0] != "queue_failed" {
		t.Fatalf("queue diagnostics: %+v %v", handler.Status(), stages)
	}
}

var attemptTestFailure = errors.New("registered job failed")

type failingAttempt struct{}

func (failingAttempt) Handle(context.Context) error { return attemptTestFailure }
func (failingAttempt) Middleware() []queue.Middleware {
	return []queue.Middleware{func(ctx context.Context, next func(context.Context) error) error {
		return laravel.ServicesOf[*Handler](ctx).QueueMiddleware()(ctx, next)
	}}
}

func TestLaravelQueueAttemptCapturesTheOriginalFailure(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := laraveltest.New(t, laravel.Options{
		Jobs: []any{failingAttempt{}},
		Register: func(app *laravel.Registrar) error {
			app.Services(handler)
			return nil
		},
	})
	client.Attempt(failingAttempt{}).AssertFailed()
	if store.count != 1 || store.last.Source != "queue_failed" || store.last.Exception.Message != attemptTestFailure.Error() ||
		store.last.Meta["attempts"] != int64(1) || store.last.Meta["job_name"] == nil {
		t.Fatalf("queue capture count=%d meta=%v diagnostics=%+v", store.count, store.last.Meta, handler.Status())
	}
}
