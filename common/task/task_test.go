package task

import (
	"context"
	"testing"
	"time"
)

func TestCloseCancelsAndWaitsForCallback(t *testing.T) {
	started := make(chan struct{})
	canceled := make(chan struct{})
	release := make(chan struct{})
	reloads := make(chan struct{}, 1)
	task := Task{Interval: time.Hour, ReloadCh: reloads, Execute: func(ctx context.Context) error {
		close(started)
		<-ctx.Done()
		close(canceled)
		<-release // final work that still uses the core
		return ctx.Err()
	}}
	if err := task.Start(true); err != nil {
		t.Fatal(err)
	}
	select {
	case <-started:
	case <-time.After(2 * time.Second):
		t.Fatal("task did not start")
	}
	done := make(chan struct{})
	go func() { task.Close(); close(done) }()
	select {
	case <-canceled:
	case <-time.After(2 * time.Second):
		t.Fatal("running callback was not canceled")
	}
	select {
	case <-done:
		t.Fatal("Close returned before the callback finished")
	case <-time.After(20 * time.Millisecond):
	}
	close(release)
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("Close did not return")
	}
	task.Close()
	if len(reloads) != 0 {
		t.Fatal("normal cancellation triggered reload")
	}
}

func TestDeadlineRequestsReload(t *testing.T) {
	reloads := make(chan struct{}, 1)
	task := Task{Interval: 5 * time.Millisecond, ReloadCh: reloads, Execute: func(ctx context.Context) error {
		<-ctx.Done()
		return ctx.Err()
	}}
	if err := task.ExecuteWithTimeout(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-reloads:
	case <-time.After(2 * time.Second):
		t.Fatal("timeout did not request reload")
	}
}
