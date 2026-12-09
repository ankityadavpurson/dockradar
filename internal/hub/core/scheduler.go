package core

import (
	"log/slog"
	"sync"
	"time"
)

// minInterval is the shortest scan interval (SCAN_INTERVAL_HOURS >= 1).
var minInterval = time.Hour

// Scheduler runs a function every interval. A run that is still going when
// the next one is due is skipped by the function itself (busy check).
type Scheduler struct {
	log *slog.Logger

	mu       sync.Mutex
	fn       func()
	interval time.Duration
	next     time.Time
	timer    *time.Timer
	running  bool
}

// NewScheduler returns a stopped scheduler.
func NewScheduler(log *slog.Logger) *Scheduler {
	if log == nil {
		log = slog.Default()
	}
	return &Scheduler{log: log}
}

// Start runs fn every interval, the first time one interval from now.
func (s *Scheduler) Start(interval time.Duration, fn func()) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.fn, s.running = fn, true
	s.arm(interval)
	s.log.Info("scheduler started", "interval", interval)
}

// arm (re)schedules the next run; s.mu must be held.
func (s *Scheduler) arm(interval time.Duration) {
	if interval < minInterval {
		interval = minInterval
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.interval, s.next = interval, time.Now().Add(interval)
	s.timer = time.AfterFunc(interval, s.fire)
}

func (s *Scheduler) fire() {
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	fn := s.fn
	s.arm(s.interval)
	s.mu.Unlock()
	s.log.Info("scheduled scan triggered")
	func() {
		defer func() {
			if r := recover(); r != nil {
				s.log.Error("error during scheduled scan", "panic", r)
			}
		}()
		fn()
	}()
}

// SetInterval reschedules: the next run is one new interval from now.
func (s *Scheduler) SetInterval(interval time.Duration) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.running {
		return
	}
	s.arm(interval)
	s.log.Info("scan interval updated", "interval", s.interval)
}

// Stop cancels future runs.
func (s *Scheduler) Stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.timer != nil {
		s.timer.Stop()
	}
	s.running = false
}

// Running reports whether the scheduler is started.
func (s *Scheduler) Running() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Next is the time of the next run, if running.
func (s *Scheduler) Next() (time.Time, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.next, s.running
}
