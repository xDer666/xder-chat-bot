package pluginhost

import (
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"xder-chat-bot/server/internal/plugin"
)

// builtinIterativePersonaFS contains the official declarative package. It is
// released to the data directory so the MCP child process remains inspectable
// and can use the same package path semantics as third-party packages.
//
//go:embed builtin/iterative-persona/**
var builtinIterativePersonaFS embed.FS

func iterativePersonaConfigFields() []plugin.ConfigField {
	return []plugin.ConfigField{
		{Key: "enabled", Label: "启用迭代人格", Description: "总开关。开启后，迭代人格会在每次对话作为系统提示携带。", Type: "boolean", Default: true, Group: "迭代人格"},
		{Key: "allowSelfEdit", Label: "允许模型自我编辑", Description: "关闭后仍携带当前文档，但不提供编辑工具。", Type: "boolean", Default: true, Group: "迭代人格"},
		{Key: "logLevel", Label: "日志级别", Type: "select", Default: "info", Options: []plugin.ConfigOption{{Value: "debug", Label: "调试"}, {Value: "info", Label: "信息"}, {Value: "warn", Label: "警告"}, {Value: "error", Label: "错误"}}, Group: "运行"},
	}
}

func iterativePersonaPackageManifest() *Package {
	base := &Package{ID: "iterative-persona", Name: "迭代人格", Version: "1.0.0", Description: "官方外挂式迭代人格插件：由 AI 亲自写下并在相处中修改属于自己的迭代人格。", Kind: "mcp", Official: true, Native: false, Core: true, Config: iterativePersonaConfigFields()}
	raw, err := builtinIterativePersonaFS.ReadFile("builtin/iterative-persona/plugin.json")
	if err != nil {
		return base
	}
	var parsed Package
	if json.Unmarshal(raw, &parsed) != nil || parsed.ID != base.ID {
		return base
	}
	parsed.Official, parsed.Native, parsed.Core = true, false, true
	return &parsed
}

func releaseBuiltinIterativePersona(dataDir string) (string, error) {
	root := filepath.Join(dataDir, "builtin-plugins", "iterative-persona")
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	dataAbs, err := filepath.Abs(dataDir)
	if err != nil {
		return "", err
	}
	if err := ensureBuiltinReleaseDir(dataAbs, rootAbs); err != nil {
		return "", err
	}
	err = fs.WalkDir(builtinIterativePersonaFS, "builtin/iterative-persona", func(path string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		rel := strings.TrimPrefix(path, "builtin/iterative-persona/")
		target := filepath.Join(rootAbs, filepath.FromSlash(rel))
		targetRel, err := filepath.Rel(rootAbs, target)
		if err != nil || targetRel == ".." || strings.HasPrefix(targetRel, ".."+string(filepath.Separator)) || filepath.IsAbs(targetRel) {
			return fmt.Errorf("builtin asset escapes release root")
		}
		if err := ensureBuiltinReleaseDir(rootAbs, filepath.Dir(target)); err != nil {
			return err
		}
		if info, err := os.Lstat(target); err == nil && (info.Mode()&os.ModeSymlink != 0 || info.IsDir()) {
			return fmt.Errorf("builtin asset target is not a regular file: %s", target)
		} else if err != nil && !os.IsNotExist(err) {
			return err
		}
		data, err := fs.ReadFile(builtinIterativePersonaFS, path)
		if err != nil {
			return err
		}
		temp := target + ".tmp"
		_ = os.Remove(temp)
		f, err := os.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return err
		}
		ok := false
		defer func() {
			if !ok {
				_ = f.Close()
				_ = os.Remove(temp)
			}
		}()
		if _, err := f.Write(data); err != nil {
			return err
		}
		if err := f.Sync(); err != nil {
			return err
		}
		if err := f.Close(); err != nil {
			return err
		}
		if err := os.Rename(temp, target); err != nil {
			if removeErr := os.Remove(target); removeErr != nil && !os.IsNotExist(removeErr) {
				return err
			}
			if err = os.Rename(temp, target); err != nil {
				return err
			}
		}
		ok = true
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("release builtin iterative-persona: %w", err)
	}
	return rootAbs, nil
}

func readBuiltinIterativePersonaManifest(dir string) (*Package, error) {
	raw, err := os.ReadFile(filepath.Join(dir, "plugin.json"))
	if err != nil {
		return nil, fmt.Errorf("read builtin iterative-persona manifest: %w", err)
	}
	var pkg Package
	decoder := json.NewDecoder(strings.NewReader(string(raw)))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&pkg); err != nil {
		return nil, fmt.Errorf("parse builtin iterative-persona manifest: %w", err)
	}
	if pkg.ID != "iterative-persona" {
		return nil, fmt.Errorf("builtin manifest id %q is invalid", pkg.ID)
	}
	pkg.Dir, pkg.Official, pkg.Native, pkg.Core = dir, true, false, true
	pkg.Kind = "mcp"
	if err := validateDeclarative(&pkg); err != nil {
		return nil, err
	}
	return &pkg, nil
}

// ensureBuiltinReleaseDir creates a directory below base and rejects symlinked
// or non-directory path components. Builtin assets are host-owned, so following
// a pre-existing symlink here could overwrite files outside the data directory.
func ensureBuiltinReleaseDir(base, target string) error {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return err
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(baseAbs, 0o700); err != nil {
		return err
	}
	baseInfo, err := os.Lstat(baseAbs)
	if err != nil {
		return err
	}
	if baseInfo.Mode()&os.ModeSymlink != 0 || !baseInfo.IsDir() {
		return fmt.Errorf("builtin release base is not a directory: %s", baseAbs)
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return fmt.Errorf("builtin release directory escapes data directory")
	}
	current := baseAbs
	if err := os.Chmod(current, 0o700); err != nil {
		return err
	}
	if rel == "." {
		return nil
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "" || part == "." {
			continue
		}
		current = filepath.Join(current, part)
		info, statErr := os.Lstat(current)
		if errors.Is(statErr, os.ErrNotExist) {
			if err := os.Mkdir(current, 0o700); err != nil {
				return err
			}
			continue
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
			return fmt.Errorf("builtin release path component is not a directory: %s", current)
		}
		if err := os.Chmod(current, 0o700); err != nil {
			return err
		}
	}
	return nil
}

func validDeclarativeToolName(name string) bool {
	if name == "" || len(name) > 64 {
		return false
	}
	for index, r := range name {
		if !(r == '_' || r == '-' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') || (index == 0 && r >= '0' && r <= '9') {
			return false
		}
	}
	return true
}
