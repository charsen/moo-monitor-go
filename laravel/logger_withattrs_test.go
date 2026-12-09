package laravel

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"go.laravel.com/log"

	"gitee.com/charsen/moo-monitor-go/capture"
	"gitee.com/charsen/moo-monitor-go/records"
)

func TestHandlerWithAttrsPreservesDelegateAndCapture(t *testing.T) {
	var output bytes.Buffer
	delegate := slog.NewJSONHandler(&output, nil)
	store := &recorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, delegate, nil)
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(handler).With("tenant", "acme")
	logger.Error("boom")
	if !strings.Contains(output.String(), `"tenant":"acme"`) {
		t.Fatalf("With attrs missing from delegate output: %s", output.String())
	}
	if store.count != 1 {
		t.Fatalf("error not captured after With, count=%d", store.count)
	}
}

func TestHandlerWithGroupPreservesDelegate(t *testing.T) {
	var output bytes.Buffer
	delegate := slog.NewJSONHandler(&output, nil)
	collector, err := capture.New(&recorder{}, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, delegate, nil)
	if err != nil {
		t.Fatal(err)
	}
	slog.New(handler).WithGroup("request").With("id", "r-1").Error("boom")
	if !strings.Contains(output.String(), `"request":{"id":"r-1"}`) {
		t.Fatalf("group attrs missing from delegate output: %s", output.String())
	}
}

func TestHandlerStatusSharedAcrossDerivedHandlers(t *testing.T) {
	collector, err := capture.New(&failingRecorder{}, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	derived := handler.WithAttrs([]slog.Attr{slog.String("k", "v")})
	_ = derived.Handle(context.Background(), slog.NewRecord(time.Now(), slog.LevelError, "boom", 0))
	if handler.Status().Failures == 0 {
		t.Fatal("derived handler status not shared with parent")
	}
}

type failingRecorder struct{}

func (*failingRecorder) Record(context.Context, records.Snapshot, time.Time) (string, error) {
	return "", context.Canceled
}
func (*failingRecorder) TagSource(context.Context, string, string, map[string]any, time.Time) (bool, error) {
	return true, nil
}

type snapshotRecorder struct{ snapshots []records.Snapshot }

func (r *snapshotRecorder) Record(_ context.Context, snapshot records.Snapshot, _ time.Time) (string, error) {
	r.snapshots = append(r.snapshots, snapshot)
	return "hash", nil
}
func (*snapshotRecorder) TagSource(context.Context, string, string, map[string]any, time.Time) (bool, error) {
	return true, nil
}

func TestHandlerWithAttrsCapturesControlKeys(t *testing.T) {
	store := &snapshotRecorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	scope, err := capture.NewEventScope(1)
	if err != nil {
		t.Fatal(err)
	}
	defer scope.Close()
	expected := errors.New("wrapped boom")
	frames := []records.Frame{{File: "app/example.go", Line: 9, Function: "run"}}
	logger := slog.New(handler).With(ExceptionKey, expected).With(FramesKey, frames).With(EventIDKey, "from-log")
	logger.ErrorContext(capture.WithEvent(context.Background(), scope, "outer"), "prefix")
	if len(store.snapshots) != 1 {
		t.Fatalf("snapshot count=%d", len(store.snapshots))
	}
	snapshot := store.snapshots[0]
	if snapshot.Exception.Message != "wrapped boom" || len(snapshot.Trace.Frames) != 1 || snapshot.Trace.Frames[0].File != "app/example.go" {
		t.Fatalf("control attrs not captured: %+v", snapshot)
	}
}

func TestHandlerCapturesLaravelLogContextAttrs(t *testing.T) {
	store := &snapshotRecorder{}
	collector, err := capture.New(store, capture.Config{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := NewHandler(collector, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	ctx := log.With(context.Background(), "tenant", "acme", "attempt", 3, "log_level", int64(99))
	slog.New(handler).ErrorContext(ctx, "boom")
	if len(store.snapshots) != 1 {
		t.Fatalf("snapshot count=%d", len(store.snapshots))
	}
	meta := store.snapshots[0].Meta
	if meta["tenant"] != "acme" || meta["attempt"] != int64(3) {
		t.Fatalf("context attrs missing: %+v", meta)
	}
	if meta["log_level"] != int64(slog.LevelError) {
		t.Fatalf("explicit log level overwritten: %+v", meta)
	}
}
