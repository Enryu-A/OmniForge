package taskqueue

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

func TestSubmitWithHooks_QueuedCancelFiresOnDoneExactlyOnce(t *testing.T) {
	q := New(1, nil, nil)
	defer q.Shutdown()

	started := make(chan struct{})
	release := make(chan struct{})
	_, err := q.Submit("blocker", "blocker", func(ctx context.Context, rep Reporter) (any, error) {
		close(started)
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil, nil
	})
	if err != nil {
		t.Fatalf("submit blocker: %v", err)
	}
	<-started

	var beforeID string
	var doneCount atomic.Int32
	var doneStatus atomic.Value
	doneCh := make(chan struct{})

	tid, err := q.SubmitWithHooks("queued_test", "queued_test", func(ctx context.Context, rep Reporter) (any, error) {
		t.Error("cancelled queued task must not execute")
		return nil, nil
	}, SubmitHooks{
		OnBeforeEnqueue: func(taskID string) {
			beforeID = taskID
		},
		OnDone: func(taskID string, status Status) {
			if taskID != beforeID {
				t.Errorf("taskID mismatch: before=%q done=%q", beforeID, taskID)
			}
			doneStatus.Store(status)
			if doneCount.Add(1) == 1 {
				close(doneCh)
			}
		},
	})
	if err != nil {
		t.Fatalf("submit queued task: %v", err)
	}
	if beforeID != tid {
		t.Fatalf("OnBeforeEnqueue did not see taskID: got %q want %q", beforeID, tid)
	}

	if err := q.Cancel(tid); err != nil {
		t.Fatalf("cancel queued task: %v", err)
	}

	select {
	case <-doneCh:
	case <-time.After(2 * time.Second):
		t.Fatal("OnDone was not called when queued task was cancelled")
	}

	close(release)
	time.Sleep(80 * time.Millisecond)

	if got := doneCount.Load(); got != 1 {
		t.Fatalf("OnDone fired %d times, want 1", got)
	}
	if got := doneStatus.Load(); got != StatusCancelled {
		t.Fatalf("OnDone status = %v, want %v", got, StatusCancelled)
	}
}

func TestSubmitWithHooks_OnBeforeEnqueueHappensBeforeFastWorkerOnDone(t *testing.T) {
	q := New(2, nil, nil)
	defer q.Shutdown()

	for i := 0; i < 50; i++ {
		var beforeRan atomic.Bool
		doneCh := make(chan struct{})
		_, err := q.SubmitWithHooks("fast", "fast", func(ctx context.Context, rep Reporter) (any, error) {
			if !beforeRan.Load() {
				t.Errorf("worker ran before OnBeforeEnqueue completed")
			}
			return nil, nil
		}, SubmitHooks{
			OnBeforeEnqueue: func(taskID string) {
				beforeRan.Store(true)
			},
			OnDone: func(taskID string, status Status) {
				if !beforeRan.Load() {
					t.Errorf("OnDone ran before OnBeforeEnqueue completed")
				}
				close(doneCh)
			},
		})
		if err != nil {
			t.Fatalf("iter %d submit: %v", i, err)
		}
		select {
		case <-doneCh:
		case <-time.After(3 * time.Second):
			t.Fatalf("iter %d timed out waiting for OnDone", i)
		}
	}
}
