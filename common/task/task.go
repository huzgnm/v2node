package task

import (
	"context"
	"errors"
	"sync"
	"time"

	log "github.com/sirupsen/logrus"
)

type Task struct {
	Name     string
	Interval time.Duration
	Execute  func(context.Context) error
	ReloadCh chan struct{}

	mu     sync.Mutex
	cancel context.CancelFunc
	done   chan struct{}
}

func (t *Task) Start(first bool) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel != nil {
		return nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	done := make(chan struct{})
	t.done = done
	go func() {
		defer close(done)
		defer cancel()
		delay := t.Interval
		if first {
			delay = 0
		}
		timer := time.NewTimer(delay)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-timer.C:
			}
			if ctx.Err() != nil {
				return
			}
			if err := t.executeWithTimeout(ctx); err != nil {
				log.Errorf("Task %s execution error: %v", t.Name, err)
				return
			}
			timer.Reset(t.Interval)
		}
	}()
	return nil
}

func (t *Task) ExecuteWithTimeout() error {
	return t.executeWithTimeout(context.Background())
}

func (t *Task) executeWithTimeout(parent context.Context) error {
	ctx, cancel := context.WithTimeout(parent, min(5*t.Interval, 5*time.Minute))
	defer cancel()

	// Run the callback in the task goroutine. The watchdog can request a
	// reload, but shutdown must still wait for all access to the core to end.
	stop := context.AfterFunc(ctx, func() {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			log.Errorf("Task %s execution timed out, reloading", t.Name)
			select {
			case t.ReloadCh <- struct{}{}:
			default:
			}
		}
	})
	err := t.Execute(ctx)
	if ctx.Err() == nil {
		stop()
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return nil
	}
	return err
}

func (t *Task) Close() {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.cancel == nil {
		return
	}
	t.cancel()
	<-t.done
	t.cancel = nil
	log.Debugf("Task %s stopped", t.Name)
}
