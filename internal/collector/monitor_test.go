package collector

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

type blockingRunner struct {
	starts atomic.Int32
	stops  atomic.Int32
}

func (r *blockingRunner) Run(ctx context.Context) {
	r.starts.Add(1)
	<-ctx.Done()
	r.stops.Add(1)
}

func TestMonitorStartsStopsAndRestartsSingleRunner(t *testing.T) {
	parent, cancelParent := context.WithCancel(context.Background())
	defer cancelParent()
	runner := &blockingRunner{}
	monitor := NewMonitor(parent, runner)

	if !monitor.Start() {
		t.Fatal("first start returned false")
	}
	waitFor(t, func() bool { return runner.starts.Load() == 1 })
	if !monitor.Running() {
		t.Fatal("monitor is not running after start")
	}
	if monitor.Start() {
		t.Fatal("second start should not create another runner")
	}

	monitor.Stop()
	if monitor.Running() {
		t.Fatal("monitor remains running after stop")
	}
	if got := runner.stops.Load(); got != 1 {
		t.Fatalf("runner stop count = %d, want 1", got)
	}

	if !monitor.Start() {
		t.Fatal("monitor could not restart after stop")
	}
	waitFor(t, func() bool { return runner.starts.Load() == 2 })
	monitor.Stop()
	if got := runner.stops.Load(); got != 2 {
		t.Fatalf("runner stop count after restart = %d, want 2", got)
	}
}

func TestMonitorDoesNotStartAfterParentCancellation(t *testing.T) {
	parent, cancel := context.WithCancel(context.Background())
	runner := &blockingRunner{}
	monitor := NewMonitor(parent, runner)
	cancel()
	if monitor.Start() {
		t.Fatal("monitor started after parent context cancellation")
	}
	if monitor.Running() || runner.starts.Load() != 0 {
		t.Fatal("runner unexpectedly started")
	}
}

func waitFor(t *testing.T, predicate func() bool) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for time.Now().Before(deadline) {
		if predicate() {
			return
		}
		time.Sleep(time.Millisecond)
	}
	t.Fatal("timed out waiting for condition")
}
