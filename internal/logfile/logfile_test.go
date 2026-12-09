package logfile

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRotation(t *testing.T) {
	p := filepath.Join(t.TempDir(), "dockradar.log")
	l, err := Open(p, 10, 2)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range []string{"aaaaaaaa\n", "bbbbbbbb\n", "cccccccc\n", "dddddddd\n"} {
		if _, err := l.Write([]byte(s)); err != nil {
			t.Fatal(err)
		}
	}
	_ = l.Close()
	read := func(name string) string { b, _ := os.ReadFile(name); return string(b) }
	if read(p) != "dddddddd\n" || read(p+".1") != "cccccccc\n" || read(p+".2") != "bbbbbbbb\n" {
		t.Fatalf("files: %q %q %q", read(p), read(p+".1"), read(p+".2"))
	}
	if _, err := os.Stat(p + ".3"); err == nil {
		t.Fatal("kept too many backups")
	}
	if _, err := l.Write([]byte("x")); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("write after close: %v", err)
	}
}
