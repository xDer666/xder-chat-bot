package voice

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"
)

// engineJobPollInterval 是等待内核真正回收引擎进程时的轮询间隔。
const engineJobPollInterval = 50 * time.Millisecond

// EngineJob 是本应用进程拉起的全部 breeze-server 子进程共用的回收容器。
//
// 为什么不是一个引擎配一个 Job Object（见 process_windows.go 的历史注释）：
//
//   - KILL_ON_JOB_CLOSE 的意思是「Job 的最后一个句柄被关闭时杀掉 Job 里的全部进程」。
//     于是「每个子进程建一个 Job、Shutdown 时关掉句柄」会在关掉句柄的同时丢掉以后还要
//     用的能力：同一个 BreezeService 再被 Prepare 一次时，旧引擎的 Job 句柄已经没了，
//     「外面还有没有引擎在跑」就再也没人能回答；
//   - 整个应用共享一个 Job 之后，「现在到底有几个引擎」变成一次内核查询就能回答的事实
//     （PIDs），「拉起新引擎之前先确认上一个真的死了」（EnsureEmpty）也才有可能做到。
//
// Windows 上它就是一个 Job Object；其它平台没有等价机制，查询与结束退化成空操作，
// 回收全部由 Shutdown 里的进程 Kill 兜底。
//
// spawns 记录本进程累计拉起过多少次引擎。正常情况下它随每次插件重建 +1，而 PIDs()
// 始终只有 0 或 1 个进程；这两个数对不上就说明有引擎没被回收。
type EngineJob struct {
	mu     sync.Mutex
	handle uintptr
	spawns int
}

// NewEngineJob 创建一个空的回收容器；句柄在第一次 Bind 时才真正建立。
func NewEngineJob() *EngineJob { return &EngineJob{} }

// Bind 把刚启动的引擎进程登记进 Job。
//
// 必须在 cmd.Start() 之后调用（AssignProcessToJobObject 需要进程句柄）。Start 与绑定
// 之间有极短的空窗，只有恰好在这段时间里父进程被杀才会漏掉一个子进程，可以接受。
// 绑定失败不阻断合成，只是退化成「强杀应用会留下引擎进程」的旧行为，所以调用方只
// 记一条 warning；但绑定之后会自检该进程确实出现在 Job 里，查不到同样报错。
func (j *EngineJob) Bind(cmd *exec.Cmd) error {
	if j == nil {
		return nil
	}
	if cmd == nil || cmd.Process == nil {
		return errors.New("引擎进程尚未启动，无法登记到 Job")
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	j.spawns++
	handle, supported, err := j.handleLocked()
	if err != nil {
		return err
	}
	if !supported {
		return nil
	}
	if err := j.bindProcessLocked(handle, cmd); err != nil {
		return err
	}
	// 自检：登记成功后这个进程必须能在 Job 里查到。查不到说明绑定其实没生效（例如被
	// 外层沙箱/容器的 Job 规则挡住），那样「最多一个引擎」就又退化成只靠记账了；
	// 这里当场报出来，而不是等到显存被两个引擎吃满才发现。
	pids, err := j.jobPIDsLocked(handle)
	if err != nil {
		return fmt.Errorf("登记引擎到 Job 后自检失败：%w", err)
	}
	for _, pid := range pids {
		if pid == cmd.Process.Pid {
			return nil
		}
	}
	return fmt.Errorf("引擎进程 %d 没有出现在引擎 Job 里，强杀应用可能留下引擎进程", cmd.Process.Pid)
}

// PIDs 返回 Job 里当前活着的引擎进程号。
//
// 这是「有没有引擎在跑」的唯一事实来源：不依赖 *exec.Cmd 的生命周期记账，
// 因此即使某次 Kill 只是被内核延迟处理，这里也仍然能看见那个进程。
func (j *EngineJob) PIDs() ([]int, error) {
	if j == nil {
		return nil, nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return nil, nil
	}
	return j.jobPIDsLocked(j.handle)
}

// Spawns 返回本进程累计拉起过的引擎次数，仅供诊断。
func (j *EngineJob) Spawns() int {
	if j == nil {
		return 0
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.spawns
}

// Terminate 结束 Job 里的全部进程（幂等，Job 之后仍然可以继续 Bind 新进程）。
func (j *EngineJob) Terminate() error {
	if j == nil {
		return nil
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.handle == 0 {
		return nil
	}
	return j.terminateJobLocked(j.handle)
}

// EnsureEmpty 保证 Job 里一个引擎进程都不剩：有就先全部结束，再轮询等到内核真正回收完。
//
// 调用点是「拉起新引擎之前」和「Shutdown 结束之后」。少这一步就会出现两个引擎同时
// 吃显存：Shutdown 只是请求结束进程，Kill 与关句柄都是异步的，返回时进程未必已经消失；
// 而 b.child 在 Shutdown 一开始就被清空了，光靠记账再也查不到那个进程。
// 等到超时仍不空时返回错误，让调用方宁可暂时不启动新引擎，也不要并存两个。
func (j *EngineJob) EnsureEmpty(timeout time.Duration) error {
	if j == nil {
		return nil
	}
	pids, err := j.PIDs()
	if err != nil {
		return err
	}
	if len(pids) == 0 {
		return nil
	}
	terminateErr := j.Terminate()
	deadline := time.Now().Add(timeout)
	for {
		pids, err = j.PIDs()
		if err != nil {
			return err
		}
		if len(pids) == 0 {
			return nil
		}
		if !time.Now().Before(deadline) {
			message := fmt.Sprintf("上一次的 breeze-server（PID %s）还没退出，为避免同时跑两个引擎，先不启动新引擎", joinPIDs(pids))
			if terminateErr != nil {
				message += "：" + terminateErr.Error()
			}
			return errors.New(message)
		}
		time.Sleep(engineJobPollInterval)
	}
}

// Verifiable 表示本平台能否直接枚举「Job 里还有哪些引擎进程」。
//
// Windows 上能（QueryInformationJobObject 给出权威结论），所以 EnsureEmpty 成功就意味着
// 内核里确实没有引擎了；其它平台查不到，只能退回去看 *exec.Cmd 的退出信号。调用方据此
// 决定「已确认退出」还是「只能等」。
func (j *EngineJob) Verifiable() bool {
	if j == nil {
		return false
	}
	return j.verifiable()
}

func joinPIDs(pids []int) string {
	parts := make([]string, 0, len(pids))
	for _, pid := range pids {
		parts = append(parts, strconv.Itoa(pid))
	}
	return strings.Join(parts, "、")
}
