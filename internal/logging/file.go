// Package logging provides bounded, owner-only daemon logs.
package logging

import (
	"fmt"
	"os"
	"sync"
)

const MaxBytes int64 = 5 * 1024 * 1024

type File struct {
	mu   sync.Mutex
	path string
	file *os.File
	size int64
}

func Open(path string) (*File, error) {
	l := &File{path: path}
	if err := l.open(); err != nil {
		return nil, err
	}
	return l, nil
}

func (l *File) open() error {
	f, err := os.OpenFile(l.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if err := f.Chmod(0o600); err != nil {
		f.Close()
		return err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return err
	}
	l.file, l.size = f, info.Size()
	return nil
}

func (l *File) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return 0, fmt.Errorf("log is closed")
	}
	if l.size > 0 && l.size+int64(len(p)) > MaxBytes {
		if err := l.file.Close(); err != nil {
			return 0, err
		}
		l.file = nil
		old := l.path + ".old"
		if err := os.Remove(old); err != nil && !os.IsNotExist(err) {
			_ = l.open()
			return 0, err
		}
		if err := os.Rename(l.path, old); err != nil {
			_ = l.open()
			return 0, err
		}
		if err := l.open(); err != nil {
			return 0, err
		}
	}
	n, err := l.file.Write(p)
	l.size += int64(n)
	return n, err
}

func (l *File) Close() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}
