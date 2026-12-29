package taskqueue

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestV2010_1_3_CancelInsideOnBeforeEnqueueWindowPreventsExecution(t *testing.T) {
	q := New(2, nil, nil)
	defer q.Shutdown()

	var executed atomic.Bool
	var doneStatus atomic.Value
	var cancelErr error

	tid, err := q.SubmitWithHooks("test_window", "Window Cancel Test", func(ctx context.Context, rep Reporter) (any, error) {
		executed.Store(true)
		return "should-not-run", nil
	}, SubmitHooks{
		OnBeforeEnqueue: func(taskID string) {
			// Exact narrow window: taskID is known, OnBeforeEnqueue is executing,
			// but q.tasks[taskID] has NOT been inserted yet!
			cancelErr = q.Cancel(taskID)
		},
		OnDone: func(_ string, st Status) {
			doneStatus.Store(st)
		},
	})
	if err != nil {
		t.Fatalf("SubmitWithHooks failed: %v", err)
	}
	if cancelErr != nil {
		t.Fatalf("Cancel inside OnBeforeEnqueue window failed: %v", cancelErr)
	}

	// Give workers a brief moment to prove the task was never dispatched.
	time.Sleep(80 * time.Millisecond)

	if executed.Load() {
		t.Fatalf("task body executed despite being cancelled inside OnBeforeEnqueue window")
	}
	gotDone, _ := doneStatus.Load().(Status)
	if gotDone != StatusCancelled {
		t.Fatalf("expected OnDone status %q, got %q", StatusCancelled, gotDone)
	}
	snap, ok := q.Get(tid)
	if !ok {
		t.Fatalf("expected cancelled task %s to be recorded in queue", tid)
	}
	if snap.Status != StatusCancelled {
		t.Fatalf("expected task snapshot status %q, got %q", StatusCancelled, snap.Status)
	}
}
