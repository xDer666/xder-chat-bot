package voiceplugin

import (
	"sync"
	"sync/atomic"

	"xder-chat-bot/server/internal/voice"
)

// EnginePool owns the expensive shared TTS/ASR engines. Character instances
// only lease them; Breeze is stopped when the last voice instance releases it.
//
// 引擎进程的回收与观测都靠 pool.job（全进程唯一的一个 Job Object，见 voice.EngineJob）：
//
//   - 每个实例拿到的 BreezeService 都绑定在同一个 Job 上，于是「本应用到底有几个
//     breeze-server 在跑」随时能查（Engines），拉起新引擎前也能先确认上一个真的死了；
//   - 最后一个租约释放时 Shutdown，并把 p.breeze 置回 nil。被 Shutdown 过的 service
//     不再复用：它内部的 shuttingDown/child 记录都只对上一次生命周期有意义，继续发给
//     新实例只会让「引擎什么时候被关掉的」这件事变得无法推断。
//
// refs 用原子量而不是 mu：插件面板拉诊断时不该因为引擎正在重建而卡上几秒。
type EnginePool struct {
	// mu 保护 breeze/asr 的创建与销毁。release 会持锁调用 Shutdown（最多几秒），这是
	// 有意的：这段时间里任何 Acquire 都必须等着，否则新实例会趁旧引擎还没死透又拉起
	// 一个，正好造出「两个引擎并存」的窗口。
	mu     sync.Mutex
	paths  voice.Paths
	job    *voice.EngineJob
	breeze *voice.BreezeService
	asr    *voice.AsrService

	refs atomic.Int32
}

func NewEnginePool(voiceRoot string) *EnginePool {
	return &EnginePool{paths: voice.ResolvePaths(voiceRoot), job: voice.NewEngineJob()}
}

// Paths exposes immutable host model paths for diagnostics.
func (p *EnginePool) Paths() voice.Paths { return p.paths }

// Acquire leases the shared engines and returns an idempotent release func.
func (p *EnginePool) Acquire() (*voice.BreezeService, *voice.AsrService, func()) {
	p.mu.Lock()
	if p.breeze == nil {
		p.breeze = voice.NewBreezeService(voice.BreezeOptions{ServerExe: p.paths.BreezeServer, Model: p.paths.BreezeModel, VoicesDir: p.paths.BreezeVoices, LogFile: p.paths.BreezeLog, Job: p.job})
	}
	if p.asr == nil {
		p.asr = voice.NewAsrService(p.paths.ASRModel, p.paths.ASRTokens, 0)
	}
	p.refs.Add(1)
	breeze, asr := p.breeze, p.asr
	p.mu.Unlock()
	var released atomic.Bool
	return breeze, asr, func() {
		// release 会被 Stop 的「等超时」与「正常收尾」两条路径各调一次，必须幂等。
		if !released.CompareAndSwap(false, true) {
			return
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		if p.refs.Add(-1) > 0 {
			return
		}
		service := p.breeze
		p.breeze = nil
		if service == nil {
			return
		}
		// 持锁关引擎：Shutdown 返回（内部已确认 Job 里没有引擎进程了）才放开锁，
		// 下一次 Acquire 因此一定拿到干净的新 service，并从那之后才允许拉起新进程。
		service.Shutdown()
	}
}

// Refs returns the current number of active voice plugin instances.
func (p *EnginePool) Refs() int { return int(p.refs.Load()) }

// EngineSnapshot 是本进程引擎进程的可观测快照，直接进插件诊断面板。
type EngineSnapshot struct {
	// Refs 是当前持有租约的插件实例数。
	Refs int `json:"refs"`
	// Count 是 Job 里活着的引擎进程数。正常恒为 0 或 1；大于 1 就是泄漏。
	Count int `json:"count"`
	// PIDs 是这些引擎的进程号，方便拿任务管理器逐一对上。
	PIDs []int `json:"pids"`
	// Spawns 是本进程累计拉起过多少次引擎。Count 恒为 1、Spawns 一直变大是正常的
	// （每次插件重建换一个新引擎）；真正要警惕的是 Count 变成 2 而没人关掉它。
	Spawns int `json:"spawns"`
	// Error 记录查询失败的原因（例如平台不支持枚举 Job 内的进程）。
	Error string `json:"error,omitempty"`
}

// Engines 报告当前的引擎进程数、进程号与累计拉起次数。
//
// 这是「最多只有一个引擎」这条不变量的可观测量：读的是 Job 里的真实进程，
// 不是 BreezeService 自己的记账 —— 记账恰恰是泄漏时最不可信的那份数据。
func (p *EnginePool) Engines() EngineSnapshot {
	snapshot := EngineSnapshot{PIDs: []int{}, Spawns: p.job.Spawns()}
	snapshot.Refs = int(p.refs.Load())
	pids, err := p.job.PIDs()
	if err != nil {
		snapshot.Error = err.Error()
		return snapshot
	}
	if len(pids) > 0 {
		snapshot.PIDs = pids
	}
	snapshot.Count = len(pids)
	return snapshot
}
