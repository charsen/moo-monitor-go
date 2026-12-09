package laravel

import (
	"context"
	"errors"
	"testing"

	"gitee.com/charsen/moo-monitor-go/capture"
)

func TestScheduledCapturesFailure(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	expected := errors.New("schedule failed")
	if actual := handler.Scheduled("nightly", func(context.Context) error { return expected })(context.Background()); !errors.Is(actual, expected) {
		t.Fatalf("error changed: %v", actual)
	}
	if store.count != 1 {
		t.Fatalf("schedule failure not captured, count=%d", store.count)
	}
}

func TestScheduleDiagnosticsKeepOriginalError(t *testing.T) {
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
	expected := errors.New("schedule failed")
	if actual := handler.Scheduled("nightly", func(context.Context) error { return expected })(context.Background()); !errors.Is(actual, expected) {
		t.Fatalf("diagnostics changed schedule error: %v", actual)
	}
	if handler.Status().Failures != 1 || len(stages) != 1 || stages[0] != "schedule_exit" {
		t.Fatalf("schedule diagnostics: %+v %v", handler.Status(), stages)
	}
}
