// Package logfile is a size-rotated log file: name, name.1 ... name.N, like
// Python's RotatingFileHandler used by DockRadar v13.
package logfile

import (
	"fmt"
	"os"
	"sync"
)

// File is an io.Writer that rotates when the file would exceed MaxBytes.
type File struct {
	Path     string
	MaxBytes int64
	Backups  int

	mu   sync.Mutex
	f    *os.File
	size int64
}

// Open opens (or creates) the log file for appending.
func Open(path string, maxBytes int64, backups int) (*File, error) {
	l := &File{Path: path, MaxBytes: maxBytes, Backups: backups}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *File) open() error {
	f, err := os.OpenFile(l.Path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o640)
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.f, l.size = f, st.Size()
	return nil
}

func (l *File) rotate() error {
	if err := l.f.Close(); err != nil {
		return err
	}
	for i := l.Backups - 1; i >= 1; i-- {
		_ = os.Rename(fmt.Sprintf("%s.%d", l.Path, i), fmt.Sprintf("%s.%d", l.Path, i+1))
	}
	if l.Backups > 0 {
		_ = os.Rename(l.Path, l.Path+".1")
	} else {
		_ = os.Truncate(l.Path, 0)
	}
	return l.open()
}

// Write appends p, rotating first when needed.
func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return 0, os.ErrClosed
	}
	if l.MaxBytes > 0 && l.size > 0 && l.size+int64(len(p)) > l.MaxBytes {
		if err := l.rotate(); err != nil {
			return 0, err
		}
	}
	n, err := l.f.Write(p)
	l.size += int64(n)
	return n, err
}

// Close closes the file.
func (l *File) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.f == nil {
		return nil
	}
	err := l.f.Close()
	l.f = nil
	return err
}
