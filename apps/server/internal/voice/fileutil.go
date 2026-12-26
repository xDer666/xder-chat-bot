package voice

import (
	"errors"
	"io/fs"
	"os"
)

// fileExists mirrors existsSync for file checks used by the missing-model messages.
func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// writeAtomicFile writes data to an owner-only temporary sibling, flushes it,
// and renames it into place. destination and tempPath must share a directory.
func writeAtomicFile(destination, tempPath string, data []byte) error {
	if err := os.Remove(tempPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	file, err := os.OpenFile(tempPath, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	closed := false
	cleanup := func() {
		if !closed {
			_ = file.Close()
			closed = true
		}
		_ = os.Remove(tempPath)
	}
	if _, err := file.Write(data); err != nil {
		cleanup()
		return err
	}
	if err := file.Sync(); err != nil {
		cleanup()
		return err
	}
	if err := file.Close(); err != nil {
		closed = true
		_ = os.Remove(tempPath)
		return err
	}
	closed = true
	if err := os.Rename(tempPath, destination); err != nil {
		_ = os.Remove(tempPath)
		return err
	}
	return nil
}
