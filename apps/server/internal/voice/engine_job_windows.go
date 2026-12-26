//go:build windows

package voice

import (
	"fmt"
	"os/exec"
	"syscall"
	"unsafe"
)

// kernel32.dll 在任何进程里都已经加载，用 syscall.NewLazyDLL 直接绑定这几个函数即可，
// 不必为几次 Job Object 调用引入 golang.org/x/sys。
var (
	kernel32DLL                   = syscall.NewLazyDLL("kernel32.dll")
	createJobObjectProc           = kernel32DLL.NewProc("CreateJobObjectW")
	setInformationJobObjectProc   = kernel32DLL.NewProc("SetInformationJobObject")
	assignProcessToJobObjectProc  = kernel32DLL.NewProc("AssignProcessToJobObject")
	queryInformationJobObjectProc = kernel32DLL.NewProc("QueryInformationJobObject")
	terminateJobObjectProc        = kernel32DLL.NewProc("TerminateJobObject")
)

const (
	// jobObjectExtendedLimitInformationClass 是 SetInformationJobObject 的
	// JobObjectExtendedLimitInformation（值为 9）信息类，limitFlags 就在它里面。
	jobObjectExtendedLimitInformationClass = 9
	// jobObjectLimitKillOnJobClose 即 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE：
	// Job 的最后一个句柄被关闭时，内核立刻结束 Job 内的全部进程。
	jobObjectLimitKillOnJobClose = 0x2000
	// AssignProcessToJobObject 要求进程句柄同时带 PROCESS_SET_QUOTA 与 PROCESS_TERMINATE。
	jobProcessSetQuota  = 0x0100
	jobProcessTerminate = 0x0001
	// jobObjectBasicProcessIdListClass 即 JobObjectBasicProcessIdList（值为 3），
	// 用来读出 Job 里当前有哪些进程。
	jobObjectBasicProcessIdListClass = 3
	// jobProcessIDBuffer 是一次最多读回的进程号个数。正常情况下 Job 里只有 0 或 1 个
	// 引擎，留出余量只是为了出问题时能一次把残留全列出来。
	jobProcessIDBuffer = 32
)

// jobObjectBasicLimitInformation 对应 Win32 的 JOBOBJECT_BASIC_LIMIT_INFORMATION。
// 字段顺序与类型必须和 Win32 结构逐字节一致，否则 SetInformationJobObject 会按错
// 的偏移读 limitFlags，绑定静默失效。
type jobObjectBasicLimitInformation struct {
	perProcessUserTimeLimit int64
	perJobUserTimeLimit     int64
	limitFlags              uint32
	minimumWorkingSetSize   uintptr
	maximumWorkingSetSize   uintptr
	activeProcessLimit      uint32
	// affinity 必须是 uintptr 宽度：Win32 里它是 ULONG_PTR，按 64 位写死会让后面
	// 的 priorityClass/schedulingClass 整体错位。
	affinity        uintptr
	priorityClass   uint32
	schedulingClass uint32
}

// jobIoCounters 对应 Win32 的 IO_COUNTERS。
type jobIoCounters struct {
	readOperationCount  uint64
	writeOperationCount uint64
	otherOperationCount uint64
	readTransferCount   uint64
	writeTransferCount  uint64
	otherTransferCount  uint64
}

// jobObjectExtendedLimitInformation 对应 Win32 的 JOBOBJECT_EXTENDED_LIMIT_INFORMATION。
type jobObjectExtendedLimitInformation struct {
	basicLimitInformation jobObjectBasicLimitInformation
	ioInfo                jobIoCounters
	processMemoryLimit    uintptr
	jobMemoryLimit        uintptr
	peakProcessMemoryUsed uintptr
	peakJobMemoryUsed     uintptr
}

// handleLocked 返回（必要时创建）Job 句柄。
//
// 整个应用只保留这一个句柄，并且一直不关：本进程被强杀（任务管理器、taskkill /F、崩溃）
// 时由内核替我们关掉它，Job 里的引擎随之退出，不会留下占着显存的孤儿进程 —— 之前 7 个
// breeze-server 残留把显存吃到 11125 MiB、合成掉到 0.25x 实时，就是这么来的。
func (j *EngineJob) handleLocked() (uintptr, bool, error) {
	if j.handle != 0 {
		return j.handle, true, nil
	}
	handle, err := createKillOnCloseJob()
	if err != nil {
		return 0, true, err
	}
	j.handle = handle
	return handle, true, nil
}

// createKillOnCloseJob 创建 Job Object 并打开 KILL_ON_JOB_CLOSE。
func createKillOnCloseJob() (uintptr, error) {
	handle, _, callErr := createJobObjectProc.Call(0, 0)
	if handle == 0 {
		return 0, win32CallError("CreateJobObject", callErr)
	}
	limits := jobObjectExtendedLimitInformation{}
	limits.basicLimitInformation.limitFlags = jobObjectLimitKillOnJobClose
	result, _, callErr := setInformationJobObjectProc.Call(
		handle,
		jobObjectExtendedLimitInformationClass,
		uintptr(unsafe.Pointer(&limits)),
		unsafe.Sizeof(limits),
	)
	if result == 0 {
		_ = syscall.CloseHandle(syscall.Handle(handle))
		return 0, win32CallError("SetInformationJobObject", callErr)
	}
	return handle, nil
}

// bindProcessLocked 把刚启动的子进程放进 Job。
func (j *EngineJob) bindProcessLocked(handle uintptr, cmd *exec.Cmd) error {
	// os/exec 内部的进程句柄不对外暴露，这里另外 OpenProcess 一份最小权限句柄，
	// 绑定完立刻关闭，不给自己留下句柄泄漏。
	process, err := syscall.OpenProcess(jobProcessSetQuota|jobProcessTerminate, false, uint32(cmd.Process.Pid))
	if err != nil {
		return fmt.Errorf("OpenProcess(%d): %w", cmd.Process.Pid, err)
	}
	defer func() {
		_ = syscall.CloseHandle(process)
	}()
	if result, _, callErr := assignProcessToJobObjectProc.Call(handle, uintptr(process)); result == 0 {
		return win32CallError("AssignProcessToJobObject", callErr)
	}
	return nil
}

// jobPIDsLocked 读出 Job 里当前活着的进程号。
//
// JOBOBJECT_BASIC_PROCESS_ID_LIST 是变长结构：前两个 DWORD 是「Job 里分配的进程总数」
// 与「本次真正填进数组的个数」，紧跟其后是 ULONG_PTR 数组（64 位下从偏移 8 开始，
// 步长 8）。这里按字节缓冲读，回避为变长结构定义一套 unsafe 类型。
func (j *EngineJob) jobPIDsLocked(handle uintptr) ([]int, error) {
	const headerSize = 8
	stride := int(unsafe.Sizeof(uintptr(0)))
	buffer := make([]byte, headerSize+stride*jobProcessIDBuffer)
	result, _, callErr := queryInformationJobObjectProc.Call(
		handle,
		jobObjectBasicProcessIdListClass,
		uintptr(unsafe.Pointer(&buffer[0])),
		uintptr(len(buffer)),
		0,
	)
	if result == 0 {
		return nil, win32CallError("QueryInformationJobObject", callErr)
	}
	returned := int(*(*uint32)(unsafe.Pointer(&buffer[4])))
	if returned > jobProcessIDBuffer {
		returned = jobProcessIDBuffer
	}
	pids := make([]int, 0, returned)
	for index := 0; index < returned; index++ {
		offset := headerSize + stride*index
		if stride == 8 {
			pids = append(pids, int(*(*uint64)(unsafe.Pointer(&buffer[offset]))))
			continue
		}
		pids = append(pids, int(*(*uint32)(unsafe.Pointer(&buffer[offset]))))
	}
	return pids, nil
}

// terminateJobLocked 结束 Job 里的全部进程。Job 本身仍然可用，之后可以继续 Bind。
func (j *EngineJob) terminateJobLocked(handle uintptr) error {
	if result, _, callErr := terminateJobObjectProc.Call(handle, 1); result == 0 {
		return win32CallError("TerminateJobObject", callErr)
	}
	return nil
}

// verifiable 在 Windows 上是 true：Job 的进程列表就是「还有几个引擎在跑」的权威答案。
func (j *EngineJob) verifiable() bool { return true }
