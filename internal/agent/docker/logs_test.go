package docker

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

// stdout and stderr frames interleave, and a frame may end mid-line.
func TestStreamLogsKeepsStreamsApart(t *testing.T) {
	frame := func(stream byte, s string) []byte {
		return append([]byte{stream, 0, 0, 0, 0, 0, byte(len(s) >> 8), byte(len(s))}, s...)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/vnd.docker.multiplexed-stream")
		for _, f := range [][]byte{
			frame(1, "out sta"), frame(2, "err line\r\n"), frame(1, "rt\n  indented\n"), frame(2, "tail"),
		} {
			_, _ = w.Write(f)
		}
	}))
	defer srv.Close()
	e, err := NewEngine(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	if err := e.StreamLogs(context.Background(), "x", 10, false, func(s string) { got = append(got, s) }); err != nil {
		t.Fatal(err)
	}
	if want := []string{"err line", "out start", "  indented", "tail"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}
