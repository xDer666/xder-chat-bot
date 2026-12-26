package voice

import (
	"bytes"
	"os"
	"strings"
	"sync"
)

const (
	breezeLastLineRunes   = 240
	breezePartialTailSize = 16 * 1024
)

// breezeLogWriter appends merged stdout/stderr bytes to the Breeze log and
// tracks the most recent non-empty line for process-exit diagnostics.
type breezeLogWriter struct {
	mu       sync.Mutex
	file     *os.File
	partial  []byte
	lastLine string
}

func newBreezeLogWriter(file *os.File) *breezeLogWriter {
	return &breezeLogWriter{file: file}
}

// Write never fails the child's output pipe: a log-file error just stops further
// disk writes while line tracking continues.
func (w *breezeLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		if _, err := w.file.Write(p); err != nil {
			_ = w.file.Close()
			w.file = nil
		}
	}
	w.partial = append(w.partial, p...)
	for {
		index := bytes.IndexByte(w.partial, '\n')
		if index < 0 {
			break
		}
		w.recordLineLocked(w.partial[:index])
		w.partial = w.partial[index+1:]
	}
	if len(w.partial) > breezePartialTailSize {
		w.partial = append(w.partial[:0], w.partial[len(w.partial)-breezePartialTailSize:]...)
	}
	return len(p), nil
}

func (w *breezeLogWriter) recordLineLocked(line []byte) {
	text := trimJS(strings.ToValidUTF8(string(line), "\uFFFD"))
	if text == "" {
		return
	}
	runes := []rune(text)
	if len(runes) > breezeLastLineRunes {
		text = string(runes[:breezeLastLineRunes])
	}
	w.lastLine = text
}

// Flush records an unterminated trailing line after the child closes its pipes.
func (w *breezeLogWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.recordLineLocked(w.partial)
		w.partial = nil
	}
}

func (w *breezeLogWriter) LastLine() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.lastLine
}

// Close flushes the tail and closes the append-only log file.
func (w *breezeLogWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if len(w.partial) > 0 {
		w.recordLineLocked(w.partial)
		w.partial = nil
	}
	if w.file == nil {
		return nil
	}
	err := w.file.Close()
	w.file = nil
	return err
}
