package laravel

import (
	"context"
	"errors"
	"testing"
	"time"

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
	_ = time.Second
}
