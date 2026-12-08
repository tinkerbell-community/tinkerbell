package agent

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/tink/agent/internal/spec"
)

// runOne runs action through the agent with exec and returns the final event it reports.
func runOne(t *testing.T, action spec.Action, exec executorFunc) spec.Event {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	var sent atomic.Bool
	reader := readerFunc(func(ctx context.Context) (spec.Action, error) {
		if sent.CompareAndSwap(false, true) {
			return action, nil
		}
		<-ctx.Done()
		return spec.Action{}, ctx.Err()
	})

	final := make(chan spec.Event, 1)
	writer := writerFunc(func(_ context.Context, e spec.Event) error {
		if e.State != spec.StateRunning {
			select {
			case final <- e:
			default:
			}
		}
		return nil
	})

	c := &Config{TransportReader: reader, RuntimeExecutor: exec, TransportWriter: writer, Retry: testRetry()}
	go c.Run(ctx, logr.Discard())

	select {
	case e := <-final:
		return e
	case <-time.After(testWaitTimeout):
		t.Fatal("the agent reported no outcome")
		return spec.Event{}
	}
}

func TestActionWithoutTimeoutIsNotCancelled(t *testing.T) {
	exec := executorFunc(func(ctx context.Context, _ spec.Action) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(50 * time.Millisecond):
			return nil
		}
	})

	if e := runOne(t, spec.Action{ID: "no-timeout"}, exec); e.State != spec.StateSuccess {
		t.Fatalf("an Action without timeoutSeconds ended %s, want %s", e.State, spec.StateSuccess)
	}
}

func TestActionTimeoutStillApplies(t *testing.T) {
	exec := executorFunc(func(ctx context.Context, _ spec.Action) error {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(3 * time.Second):
			return errors.New("the deadline was not applied")
		}
	})

	if e := runOne(t, spec.Action{ID: "timeout", TimeoutSeconds: 1}, exec); e.State != spec.StateTimeout {
		t.Fatalf("an Action past its timeoutSeconds ended %s, want %s", e.State, spec.StateTimeout)
	}
}

func TestActionIsRetried(t *testing.T) {
	var runs atomic.Int32
	exec := executorFunc(func(context.Context, spec.Action) error {
		if runs.Add(1) < 3 {
			return errors.New("transient failure")
		}
		return nil
	})

	if e := runOne(t, spec.Action{ID: "flaky", Retries: 3}, exec); e.State != spec.StateSuccess {
		t.Fatalf("an Action that succeeds on its third of 3 tries ended %s, want %s", e.State, spec.StateSuccess)
	}

	if got := runs.Load(); got != 3 {
		t.Fatalf("ran %d times, want 3", got)
	}
}

// TestRuntimeIsToldWhichAttemptItRuns verifies that each try of an Action tells the runtime its
// attempt number and whether another try follows, so it can keep a failed attempt's resources
// apart from the next one's and discard them once that next one is coming.
func TestRuntimeIsToldWhichAttemptItRuns(t *testing.T) {
	type try struct {
		attempt   int
		willRetry bool
	}
	tests := map[string]struct {
		retries int
		want    []try
	}{
		"no retries":  {retries: 0, want: []try{{1, false}}},
		"three tries": {retries: 3, want: []try{{1, true}, {2, true}, {3, false}}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			var got []try
			exec := executorFunc(func(_ context.Context, a spec.Action) error {
				got = append(got, try{a.Attempt, a.WillRetry})
				return errors.New("always fails")
			})
			if e := runOne(t, spec.Action{ID: "x", Retries: tt.retries}, exec); e.State != spec.StateFailure {
				t.Fatalf("ended %s, want %s", e.State, spec.StateFailure)
			}
			if len(got) != len(tt.want) {
				t.Fatalf("got tries %v, want %v", got, tt.want)
			}
			for i := range got {
				if got[i] != tt.want[i] {
					t.Fatalf("got tries %v, want %v", got, tt.want)
				}
			}
		})
	}
}
