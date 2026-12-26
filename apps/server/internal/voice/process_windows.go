//go:build windows

package voice

import (
	"fmt"
	"os/exec"
	"syscall"
)

// 本文件只剩「Windows 上启动子进程」的公共小事：窗口隐藏与 Win32 错误归一。
// Job Object 那套回收机制在 engine_job_windows.go（见 EngineJob）。
//
// 手动验证「引擎不会变成孤儿」（Windows，PowerShell）：先启动后端并成功合成一次语音，
// 用 Get-Process breeze-server | Select-Object Id,StartTime 记下引擎 PID；然后找到后端
// 本体进程的 PID，执行 Stop-Process -Id <后端PID> -Force 强杀；紧接着再执行一次
// Get-Process breeze-server -ErrorAction SilentlyContinue，修复后应当没有任何输出，
// 修复前则能看到引擎继续存活并占着显存。若同时开过多个后端，可以用
// Get-CimInstance Win32_Process -Filter 'Name="breeze-server.exe"' 里的 ParentProcessId
// 判断某个引擎属于哪个后端。反向自检：临时让 EngineJob.Bind 直接返回 nil 重跑以上步骤，
// 应当能复现残留的引擎进程，以此确认验证手法本身有效。

// hideWindow starts child processes without allocating a visible console window.
func hideWindow(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
}

// win32CallError 把 LazyProc.Call 的 lastErr 归一成可读错误：有的失败路径不会带错误码。
func win32CallError(name string, callErr error) error {
	if errno, ok := callErr.(syscall.Errno); ok && errno != 0 {
		return fmt.Errorf("%s: %w", name, errno)
	}
	return fmt.Errorf("%s 调用失败", name)
}
