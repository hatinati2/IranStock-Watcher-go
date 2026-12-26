package collector

import (
	"context"
	"sync"
)

// Runner is the cancellable background collector loop.
type Runner interface {
	Run(context.Context)
}

// Monitor owns at most one collector goroutine and lets the panel start or
// stop it without restarting the HTTP server.
type Monitor struct {
	parent context.Context
	runner Runner

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func NewMonitor(parent context.Context, runner Runner) *Monitor {
	if parent == nil {
		parent = context.Background()
	}
	return &Monitor{parent: parent, runner: runner}
}

// Start starts a new collection loop. It returns false when one is already
// running or the parent application context has been cancelled.
func (m *Monitor) Start() bool {
	if m == nil || m.runner == nil || m.parent.Err() != nil {
		return false
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.done != nil {
		return false
	}

	ctx, cancel := context.WithCancel(m.parent)
	done := make(chan struct{})
	m.cancel = cancel
	m.done = done
	go func() {
		m.runner.Run(ctx)
		m.mu.Lock()
		if m.done == done {
			m.cancel = nil
			m.done = nil
		}
		m.mu.Unlock()
		close(done)
	}()
	return true
}

// Stop requests cancellation and waits until the current collection loop exits.
func (m *Monitor) Stop() {
	if m == nil {
		return
	}
	m.mu.Lock()
	cancel := m.cancel
	done := m.done
	if cancel != nil {
		cancel()
	}
	m.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (m *Monitor) Running() bool {
	if m == nil {
		return false
	}
	m.mu.Lock()
	done := m.done
	m.mu.Unlock()
	if done == nil {
		return false
	}
	select {
	case <-done:
		return false
	default:
		return true
	}
}
