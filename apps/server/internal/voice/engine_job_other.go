//go:build !windows

package voice

import "os/exec"

// handleLocked 在非 Windows 平台上没有 Job Object 可建：这里没有「父进程句柄消失
// 即连带结束子进程」的内核机制，引擎回收全部由 Shutdown 里的进程 Kill 负责。
func (j *EngineJob) handleLocked() (uintptr, bool, error) { return 0, false, nil }

// bindProcessLocked 是空操作：本平台不支持把子进程登记进 Job。
func (j *EngineJob) bindProcessLocked(handle uintptr, cmd *exec.Cmd) error { return nil }

// jobPIDsLocked 是空操作：本平台无法枚举「某个容器里的进程」。
func (j *EngineJob) jobPIDsLocked(handle uintptr) ([]int, error) { return nil, nil }

// terminateJobLocked 是空操作。
func (j *EngineJob) terminateJobLocked(handle uintptr) error { return nil }

// verifiable 在非 Windows 平台上是 false：没有 Job 可供枚举。
func (j *EngineJob) verifiable() bool { return false }
