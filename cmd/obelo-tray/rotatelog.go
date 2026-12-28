package main

import (
	"errors"
	"os"
	"path/filepath"
	"sync"
)

// defaultTrayLogMaxBytes caps the active tray/server log file before it rotates
// to obelo.log.1 (keeping total footprint bounded to ~20 MiB, matching
// cmd/obelo/rotatelog.go).
const defaultTrayLogMaxBytes int64 = 10 * 1024 * 1024

// rotatingLogWriter is a concurrency-safe io.WriteCloser that appends log
// output to path and rotates path to path+".1" once an incoming write would
// push the file past maxBytes.
//
// Rotation closes the active handle before renaming and removes any prior
// backup first so it works cleanly on Windows, where renaming an open file or
// renaming over an existing destination can fail.
type rotatingLogWriter struct {
	mu       sync.Mutex
	path     string
	maxBytes int64
	file     *os.File
	size     int64
	closed   bool
}

func newRotatingLogWriter(path string, maxBytes int64) (*rotatingLogWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, size, err := openAppendLog(path)
	if err != nil {
		return nil, err
	}
	return &rotatingLogWriter{
		path:     path,
		maxBytes: maxBytes,
		file:     f,
		size:     size,
	}, nil
}

func openAppendLog(path string) (*os.File, int64, error) {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, 0, err
	}
	info, err := f.Stat()
	if err != nil {
		_ = f.Close()
		return nil, 0, err
	}
	return f, info.Size(), nil
}

func (w *rotatingLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return 0, os.ErrClosed
	}
	if w.file == nil {
		f, size, err := openAppendLog(w.path)
		if err != nil {
			return 0, err
		}
		w.file = f
		w.size = size
	}

	if w.maxBytes > 0 && w.size > 0 && w.size+int64(len(p)) > w.maxBytes {
		if err := w.rotateLocked(); err != nil {
			return 0, err
		}
	}

	n, err := w.file.Write(p)
	w.size += int64(n)
	return n, err
}

func (w *rotatingLogWriter) rotateLocked() error {
	if w.file != nil {
		if err := w.file.Close(); err != nil {
			return err
		}
		w.file = nil
	}

	backup := w.path + ".1"
	if err := os.Remove(backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := os.Rename(w.path, backup); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}

	f, size, err := openAppendLog(w.path)
	if err != nil {
		return err
	}
	w.file = f
	w.size = size
	return nil
}

func (w *rotatingLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.closed {
		return nil
	}
	w.closed = true
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
