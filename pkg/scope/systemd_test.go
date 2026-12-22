package scope

import (
	"context"
	"os"
	"testing"
	"time"

	"github.com/Ruakij/go-csi-fuse-supervisor/internal/fakesystemd"
)

// within fails the test when f does not return in time.
func within(t *testing.T, d time.Duration, f func() error) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- f() }()
	select {
	case err := <-done:
		return err
	case <-time.After(d):
		t.Fatalf("still blocked after %s", d)
		return nil
	}
}

func newFakeManager(t *testing.T, onJob func(*fakesystemd.Fake)) *Manager {
	t.Helper()
	fakesystemd.Start(t, onJob)
	m, err := New(context.Background(), Config{Prefix: "csi-x-", Lifetime: Systemd})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestAdoptAndStopWaitForTheJob(t *testing.T) {
	m := newFakeManager(t, (*fakesystemd.Fake).Finish)
	if err := within(t, 10*time.Second, func() error { return m.Adopt(context.Background(), "a", os.Getpid()) }); err != nil {
		t.Errorf("Adopt = %v", err)
	}
	if err := within(t, 10*time.Second, func() error { return m.Stop(context.Background(), "a") }); err != nil {
		t.Errorf("Stop = %v", err)
	}
}

// The outcome of a job arrives on the connection only, so a connection that
// closes after the job was queued ends the wait, deadline or not.
func TestAdoptAndStopReturnWhenTheConnectionIsLost(t *testing.T) {
	m := newFakeManager(t, func(f *fakesystemd.Fake) {
		time.Sleep(100 * time.Millisecond)
		f.Drop()
	})
	if err := within(t, 10*time.Second, func() error { return m.Adopt(context.Background(), "a", os.Getpid()) }); err == nil {
		t.Error("Adopt succeeded without an outcome")
	}
	if err := within(t, 10*time.Second, func() error { return m.Stop(context.Background(), "a") }); err == nil {
		t.Error("Stop succeeded without an outcome")
	}
}
