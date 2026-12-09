package core

import (
	"sync/atomic"
	"testing"
	"time"
)

func TestScheduler(t *testing.T) {
	minInterval = 10 * time.Millisecond
	defer func() { minInterval = time.Hour }()
	s := NewScheduler(nil)
	if _, ok := s.Next(); ok || s.Running() {
		t.Fatal("running before Start")
	}
	var runs atomic.Int32
	before := time.Now()
	s.Start(time.Millisecond, func() { runs.Add(1) }) // clamped to minInterval
	// Compared with the start time, not now: under load the 10ms may
	// already have passed by the time Next is read.
	next, ok := s.Next()
	if !ok || !next.After(before) {
		t.Fatalf("next = %v %v", next, ok)
	}
	deadline := time.Now().Add(2 * time.Second)
	for runs.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if runs.Load() < 2 {
		t.Fatalf("ran %d times", runs.Load())
	}
	s.SetInterval(time.Hour)
	if next, _ := s.Next(); time.Until(next) < 59*time.Minute {
		t.Fatalf("SetInterval: next in %v", time.Until(next))
	}
	s.Stop()
	if s.Running() {
		t.Fatal("still running")
	}
}

func TestPyTimeAndList(t *testing.T) {
	ts := time.Date(2026, 12, 9, 10, 4, 5, 123456789, time.UTC)
	if got := pyTime(ts); got != "2026-12-09T10:04:05.123456+00:00" {
		t.Fatalf("pyTime = %q", got)
	}
	if got := pyList([]string{"a", "it's", `back\slash`}); got != `['a', "it's", 'back\\slash']` {
		t.Fatalf("pyList = %q", got)
	}
}
