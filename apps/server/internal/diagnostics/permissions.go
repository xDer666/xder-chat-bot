package diagnostics

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	privateDirMode  os.FileMode = 0o700
	privateFileMode os.FileMode = 0o600
)

// tightenLogTree best-effort narrows existing log paths below root. It walks
// every component with Lstat and refuses to chmod when a component is a
// symlink or the target has an unexpected type. Errors are intentionally
// ignored: permission tightening must never interfere with logging.
func tightenLogTree(root, target string, wantDir bool) {
	if runtime.GOOS == "windows" || root == "" || target == "" {
		return
	}
	rel, err := filepath.Rel(root, target)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return
	}
	if !tightenOne(root, true) {
		return
	}
	if rel == "." {
		return
	}
	current := root
	parts := strings.Split(rel, string(os.PathSeparator))
	for index, part := range parts {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		isDir := wantDir || index < len(parts)-1
		if !tightenOne(current, isDir) {
			return
		}
	}
}

func tightenOne(path string, wantDir bool) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 {
		return false
	}
	mode := privateFileMode
	if wantDir {
		if !info.IsDir() {
			return false
		}
		mode = privateDirMode
	} else if !info.Mode().IsRegular() {
		return false
	}
	if info.Mode().Perm()&^mode == 0 {
		return true
	}
	_ = os.Chmod(path, mode)
	return true
}
