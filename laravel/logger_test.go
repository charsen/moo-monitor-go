package laravel

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

type recorder struct {
	count int
	last  records.Snapshot
}

func (r *recorder) Record(_ context.Context, snapshot records.Snapshot, _ time.Time) (string, error) {
	r.count++
	r.last = snapshot
	return "hash", nil
}
func (*recorder) TagSource(context.Context, string, string, map[string]any, time.Time) (bool, error) {
	return true, nil
}

func TestHandlerCapturesErrorOnly(t *testing.T) {
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := handler.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelInfo, "info", 0)); err != nil {
		t.Fatal(err)
	}
	if store.count != 0 {
		t.Fatalf("info captured, count=%d", store.count)
	}
	if err := handler.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelError, "boom", 0)); err != nil {
		t.Fatal(err)
	}
	if store.count != 1 {
		t.Fatalf("error not captured, count=%d", store.count)
	}
}
