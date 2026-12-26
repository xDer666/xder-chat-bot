package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const usageText = "XDer 本地诊断日志查看器（只读）\n" +
	"\n" +
	"用法:\n" +
	"  npm run diagnostics -- list [--limit 10]\n" +
	"  npm run diagnostics -- latest [--full] [--json]\n" +
	"  npm run diagnostics -- show <generationId> [--full] [--json]\n" +
	"  npm run diagnostics -- runtime [--limit 40] [--level warn|error] [--grep 文本] [--json]\n" +
	"\n" +
	"list      最近若干轮诊断摘要（默认 10 条）\n" +
	"latest    打开最新一轮；默认显示摘要，--full 显示完整模型请求\n" +
	"show      按生成 ID 打开某一轮，可用 --json 输出原始事件\n" +
	"runtime   查看应用运行日志；--level 按级别筛选，--grep 按文本筛选\n" +
	"默认数据目录可用环境变量 XDER_DATA_DIR 覆盖。"

type envSource struct {
	goos      string
	lookupEnv func(string) (string, bool)
	home      func() (string, error)
}

type logPaths struct {
	logsRoot    string
	turnsRoot   string
	runtimeRoot string
}

type options struct {
	positional []string
	flags      map[string]bool
	values     map[string]string
}

func main() {
	exitCode := run(os.Args[1:], os.Stdout, os.Stderr, envSource{
		goos:      runtime.GOOS,
		lookupEnv: os.LookupEnv,
		home:      os.UserHomeDir,
	})
	if exitCode != 0 {
		os.Exit(exitCode)
	}
}

func newLogPaths(dataDir string) logPaths {
	logsRoot := filepath.Join(dataDir, "logs")
	return logPaths{
		logsRoot:    logsRoot,
		turnsRoot:   filepath.Join(logsRoot, "turns"),
		runtimeRoot: filepath.Join(logsRoot, "runtime"),
	}
}

func resolveDataDir(env envSource) (string, error) {
	lookupEnv := env.lookupEnv
	if lookupEnv == nil {
		lookupEnv = os.LookupEnv
	}
	getHome := env.home
	if getHome == nil {
		getHome = os.UserHomeDir
	}
	goos := env.goos
	if goos == "" {
		goos = runtime.GOOS
	}
	if explicit, ok := lookupEnv("XDER_DATA_DIR"); ok {
		if !filepath.IsAbs(explicit) {
			return "", errors.New("XDER_DATA_DIR 必须是绝对路径")
		}
		return explicit, nil
	}
	if goos == "windows" {
		if base, ok := lookupEnv("LOCALAPPDATA"); ok && filepath.IsAbs(base) {
			return filepath.Join(base, "XDerChatBot"), nil
		}
		home, err := getHome()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "AppData", "Local", "XDerChatBot"), nil
	}
	if goos == "darwin" {
		home, err := getHome()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, "Library", "Application Support", "XDerChatBot"), nil
	}
	if base, ok := lookupEnv("XDG_DATA_HOME"); ok && filepath.IsAbs(base) {
		return filepath.Join(base, "xder-chat-bot"), nil
	}
	home, err := getHome()
	if err != nil {
		return "", err
	}
	return filepath.Join(home, ".local", "share", "xder-chat-bot"), nil
}

func parseOptions(args []string) (options, error) {
	parsed := options{
		flags:  make(map[string]bool),
		values: make(map[string]string),
	}
	for index := 0; index < len(args); index++ {
		token := args[index]
		if token == "-h" {
			parsed.flags["help"] = true
			continue
		}
		if !strings.HasPrefix(token, "--") {
			parsed.positional = append(parsed.positional, token)
			continue
		}
		body := strings.TrimPrefix(token, "--")
		name := body
		inline := ""
		hasInline := false
		if equals := strings.IndexByte(body, '='); equals >= 0 {
			name = body[:equals]
			inline = body[equals+1:]
			hasInline = true
		}
		if name == "json" || name == "full" || name == "help" {
			parsed.flags[name] = true
			continue
		}
		if !hasInline {
			if index+1 >= len(args) || strings.HasPrefix(args[index+1], "--") {
				return parsed, fmt.Errorf("选项 --%s 缺少值", name)
			}
			index++
			inline = args[index]
		}
		parsed.values[name] = inline
	}
	return parsed, nil
}

func numOption(parsed options, name string, fallback int) (int, error) {
	raw, ok := parsed.values[name]
	if !ok {
		return fallback, nil
	}
	value, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || value < 1 || value > 10000 {
		return 0, fmt.Errorf("--%s 必须是正整数", name)
	}
	return value, nil
}

func fail(stderr io.Writer, err error) {
	_, _ = fmt.Fprintf(stderr, "诊断日志查看失败：%v\n", err)
}

func run(args []string, stdout, stderr io.Writer, env envSource) int {
	command := "list"
	var rest []string
	if len(args) > 0 {
		command = args[0]
		rest = args[1:]
	}
	parsed, err := parseOptions(rest)
	if err != nil {
		fail(stderr, err)
		return 1
	}
	if command == "help" || command == "--help" || command == "-h" || parsed.flags["help"] {
		_, _ = fmt.Fprintln(stdout, usageText)
		return 0
	}

	dataDir, err := resolveDataDir(env)
	if err != nil {
		fail(stderr, err)
		return 1
	}
	paths := newLogPaths(dataDir)
	switch command {
	case "list":
		if err := listTurns(paths, parsed, stdout); err != nil {
			fail(stderr, err)
			return 1
		}
		return 0
	case "latest":
		turns, err := loadTurns(paths.turnsRoot)
		if err != nil {
			fail(stderr, err)
			return 1
		}
		if len(turns) == 0 {
			_, _ = fmt.Fprintf(stdout, "暂无每轮诊断记录。目录：%s\n", paths.turnsRoot)
			return 0
		}
		generationID, ok := snapshotGenerationID(turns[0].snapshot)
		if !ok {
			fail(stderr, errors.New("生成 ID 格式不正确"))
			return 1
		}
		exitCode, err := showByID(paths, generationID, parsed, stdout, stderr)
		if err != nil {
			fail(stderr, err)
			return 1
		}
		return exitCode
	case "show":
		if len(parsed.positional) == 0 {
			fail(stderr, errors.New("缺少 generationId"))
			return 1
		}
		exitCode, err := showByID(paths, parsed.positional[0], parsed, stdout, stderr)
		if err != nil {
			fail(stderr, err)
			return 1
		}
		return exitCode
	case "runtime":
		if err := readRuntime(paths, parsed, stdout); err != nil {
			fail(stderr, err)
			return 1
		}
		return 0
	default:
		_, _ = fmt.Fprintln(stdout, usageText)
		return 1
	}
}
