package agent

import (
	"context"
	"io"
	"log/slog"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"
)

func TestWSURL(t *testing.T) {
	for in, want := range map[string]string{
		"https://dr.example.com":        "wss://dr.example.com/api/agent/ws",
		"http://10.0.0.2:8080/":         "ws://10.0.0.2:8080/api/agent/ws",
		"https://example.com/dockradar": "wss://example.com/dockradar/api/agent/ws",
		"wss://x?y=1":                   "wss://x/api/agent/ws",
	} {
		if got, err := WSURL(in); err != nil || got != want {
			t.Errorf("WSURL(%q) = %q, %v; want %q", in, got, err, want)
		}
	}
	for _, bad := range []string{"", "dr.example.com", "ftp://x"} {
		if _, err := WSURL(bad); err == nil {
			t.Errorf("WSURL(%q) accepted", bad)
		}
	}
}

func TestLoadOrCreateKey(t *testing.T) {
	p := filepath.Join(t.TempDir(), "sub", "agent.key")
	k1, err := LoadOrCreateKey(p)
	if err != nil {
		t.Fatal(err)
	}
	k2, err := LoadOrCreateKey(p)
	if err != nil || !k1.Equal(k2) {
		t.Fatalf("key not kept: %v", err)
	}
}

func TestWatchDebounced(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var pushes atomic.Int32
	watch := func(ctx context.Context, changed func()) error {
		for i := 0; i < 20; i++ { // a burst of events
			changed()
			time.Sleep(time.Millisecond)
		}
		<-ctx.Done()
		return ctx.Err()
	}
	go WatchDebounced(ctx, watch, 100*time.Millisecond, func() { pushes.Add(1) }, slog.New(slog.NewTextHandler(io.Discard, nil)))
	time.Sleep(400 * time.Millisecond)
	if n := pushes.Load(); n != 1 {
		t.Fatalf("pushes = %d, want 1 per burst", n)
	}
}
