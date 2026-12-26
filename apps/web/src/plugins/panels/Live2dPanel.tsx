import { Alert, Badge, Button, Skeleton } from "@mantine/core";
import type { PluginEntry } from "@xder/contracts";
import { useEffect, useState, type ReactNode } from "react";
import {
  fetchCharacterCredit,
  type CharacterCredit,
} from "../../character/live2d";
import styles from "./Live2dPanel.module.css";

/**
 * 角色立绘（live2d）插件面板：这个插件自己的设置页签。
 *
 * 为什么署名在这里、而不在「基础对话」里：立绘模型是 live2d 插件的资产，模型名、作者、
 * 来源和许可都归它解释。挂在 core-chat 名下会让人以为模型是文字对话能力的一部分，也违反
 * 「一个设置只能有一个家，就是它所属的插件」这条规范；所以「关于角色形象」整块从
 * CoreChatPanel 搬到了这里，原处不再保留副本。
 *
 * 这里全部是只读信息，没有任何可以写的设置：
 *   1. 角色形象：模型名、作者、来源、许可全文，来自 GET /api/v1/live2d/descriptor
 *      （经 fetchCharacterCredit 归一化），代码里不写死模型名与作者；
 *   2. 渲染：立绘用的运行时与贴图分辨率，都是运行时代码和模型资产本身的事实；
 *   3. 不可再分发：模型与运行时脚本不进仓库、不随插件分发，界面只做呈现。
 */

/** 与其它面板一致：详情页把当前人物和这条插件记录一起递进来。 */
export type Live2dPanelProps = { characterId: string; entry: PluginEntry };

/**
 * 描述文件读取的三个阶段。读不到就一律算 missing：面板分不出「本机还没放模型」和
 * 「描述文件坏了」，硬猜只会误导人，所以两种情况共用一套说明。
 */
type CreditPhase = "loading" | "ready" | "missing";

/**
 * 读一次署名信息。fetchCharacterCredit 读不到时返回 null 而不抛错，所以结果只有
 * ready / missing 两种。attempt 只用来让「重新读取」再触发同一个 effect：
 * 这份数据是静态文件，不值得引入查询缓存，也就不需要 Promise 进 state。
 */
function useCharacterCredit() {
  const [attempt, setAttempt] = useState(0);
  const [credit, setCredit] = useState<CharacterCredit | null>(null);
  const [phase, setPhase] = useState<CreditPhase>("loading");

  useEffect(() => {
    let cancelled = false;
    setPhase("loading");
    void fetchCharacterCredit().then(
      (value) => {
        if (cancelled) return;
        setCredit(value);
        setPhase(value ? "ready" : "missing");
      },
      () => {
        // 实现万一改成会抛错，也停在 missing：读署名不该让整块面板炸掉。
        if (cancelled) return;
        setCredit(null);
        setPhase("missing");
      },
    );
    return () => {
      cancelled = true;
    };
  }, [attempt]);

  return {
    phase,
    credit,
    reload: () => setAttempt((current) => current + 1),
  };
}

/**
 * 一行「术语 → 内容」。用 dl/dt/dd 而不是 div 包 span：
 * 读屏会把模型名、作者、许可读成成对的字段，而不是一串没有关系的短语。
 */
function Row({ term, children }: { term: string; children: ReactNode }) {
  return (
    <div className={styles.row}>
      <dt className={styles.term}>{term}</dt>
      <dd className={styles.value}>{children}</dd>
    </div>
  );
}

/** 角色形象：只读署名块。授权要求界面上能读到完整的模型署名，所以许可全文逐字显示。 */
function CharacterCreditSection({
  phase,
  credit,
  onRetry,
}: {
  phase: CreditPhase;
  credit: CharacterCredit | null;
  onRetry: () => void;
}) {
  return (
    <section className={styles.section} aria-labelledby="live2d-credit-heading">
      <div className={styles.sectionHead}>
        <h3 id="live2d-credit-heading">角色形象</h3>
        <span className={styles.sectionHint}>
          只读 · <code>GET /api/v1/live2d/descriptor</code>
        </span>
      </div>
      <p className={styles.hint}>
        立绘模型由作者免费配布，授权要求在界面上显示署名。
        下面四项都来自当前加载的那个模型的描述文件，代码里不写死模型名、作者与来源。
      </p>

      {phase === "loading" && (
        <div className={styles.skeletonWrap} role="status" aria-live="polite">
          <p className={styles.note}>正在读取角色形象信息…</p>
          <Skeleton height={92} radius="md" />
        </div>
      )}

      {phase === "missing" && (
        <Alert color="gray" title="没有读到角色形象描述文件">
          聊天页会退回静态头像，所以这里没有模型名、作者与许可可以显示。
          描述文件由服务从数据目录的 live2d/ 目录读出；这一条只说明本机还没有可读的模型描述，不代表插件坏了。
          <Button mt="sm" size="xs" variant="default" onClick={onRetry}>
            重新读取
          </Button>
        </Alert>
      )}

      {phase === "ready" && credit !== null && (
        <>
          <dl className={styles.list}>
            <Row term="模型名">{credit.name}</Row>
            <Row term="作者署名">{credit.author}</Row>
            <Row term="来源">
              {credit.source}
              {credit.sourceUrl ? (
                <>
                  {" "}
                  <a
                    className={styles.link}
                    href={credit.sourceUrl}
                    target="_blank"
                    rel="noreferrer noopener"
                  >
                    作者发布页
                  </a>
                </>
              ) : null}
            </Row>
            <Row term="许可全文">{credit.licenseText}</Row>
          </dl>
          {credit.shortCredit ? (
            <p className={styles.hint}>
              聊天页立绘角落那行短署名也取自这份描述文件：{credit.shortCredit}；完整信息就是上面四项。
            </p>
          ) : null}
          {credit.attributionNote ? (
            <p className={styles.hint}>{credit.attributionNote}</p>
          ) : null}
          <p className={styles.source}>
            描述文件 id {credit.id}；换模型就是换数据目录 live2d/ 下的描述文件，这个面板只读取，不修改。
          </p>
        </>
      )}
    </section>
  );
}

/**
 * 渲染：说明立绘是怎么画出来的。这些都写在运行时代码与模型资产里，界面改不了，
 * 所以按「固定事实」呈现，不伪装成可编辑的设置项。
 */
function RenderSection() {
  return (
    <section className={styles.section} aria-labelledby="live2d-render-heading">
      <div className={styles.sectionHead}>
        <h3 id="live2d-render-heading">渲染</h3>
        <span className={styles.sectionHint}>固定事实 · 界面不可调</span>
      </div>
      <dl className={styles.list}>
        <Row term="渲染栈">
          pixi.js + pixi-live2d-display-mulmotion（Cubism 4 的 UMD 构建）。
          用 mulmotion 分支而不是官方 pixi-live2d-display 0.4.0：官方把裁剪遮罩的上下文上限固定在 36，这个模型需要 49 个，
          超出部分的 drawable 会静默出错（表现为脸部出现黑块）；mulmotion 把上限提到 999 就没问题。
        </Row>
        <Row term="贴图分辨率">
          2048：模型自带 textures-2048 这一档的贴图集，渲染时直接用，不额外生成或压缩。
        </Row>
        <Row term="运行时脚本">
          Cubism Core、pixi、cubism4 三个文件按这个顺序注入，成功一次后整个页面共用；
          优先用服务从数据目录 live2d/runtime/ 提供的本地副本，本地副本缺失才回退 CDN。
        </Row>
        <Row term="加载失败时">
          回退静态头像——模型不可用时聊天页不会白屏，只是没有立绘。
        </Row>
      </dl>
      <p className={styles.hint}>
        这几项都不能在界面上改：分辨率与图层是模型自带资产的一部分，改它等于改模型；
        画布尺寸由聊天页的槽位自己决定（宽屏走 chat.stage，窄屏走 chat.background）。
      </p>
    </section>
  );
}

/**
 * 不可再分发：先把「模型不随插件走」这个固定事实说清楚，再按描述文件里的
 * redistributable 说明当前这份许可。许可状态读不到时只说读不到，不替作者下结论。
 */
function RedistributionSection({
  phase,
  redistributable,
}: {
  phase: CreditPhase;
  redistributable: boolean | null;
}) {
  return (
    <section className={styles.section} aria-labelledby="live2d-redistribution-heading">
      <div className={styles.sectionHead}>
        <h3 id="live2d-redistribution-heading">不可再分发</h3>
        {phase === "ready" && redistributable !== null ? (
          <Badge
            size="xs"
            variant="light"
            color={redistributable ? "green" : "orange"}
          >
            {redistributable ? "描述文件：可再分发" : "描述文件：禁止再分发"}
          </Badge>
        ) : (
          <span className={styles.sectionHint}>许可状态待读取</span>
        )}
      </div>
      <p className={styles.notice}>
        模型文件与三个运行时脚本都是使用者的本机资产，放在服务数据目录的 live2d/ 下（Windows 上是 %LOCALAPPDATA%\XDerChatBot\live2d\）。
        它们不进这个仓库，也不随 live2d 插件分发：插件只负责把模型画到槽位上，
        这个面板只呈现描述文件里的信息，没有导出、打包或下载模型的入口。
      </p>
      {phase === "missing" ? (
        <p className={styles.hint}>
          读不到描述文件，所以判断不了这份许可；但无论读得到读不到，模型文件都不会随插件分发。
        </p>
      ) : null}
      {phase === "ready" && redistributable === false ? (
        <p className={styles.hint}>
          描述文件把当前模型标为不可再分发：它只能在这台已经放好模型的机器上加载，换机器时模型文件要由使用者自己从作者那里取得。
          界面上的署名也是这个条件的一部分，所以上面那四项不能删掉。
        </p>
      ) : null}
      {phase === "ready" && redistributable === true ? (
        <p className={styles.hint}>
          描述文件把当前模型标为可再分发；
          即便如此，仓库和插件包里也不带模型文件，能不能分发仍以作者自己的说明为准。
        </p>
      ) : null}
    </section>
  );
}

export function Live2dPanel({ entry }: Live2dPanelProps) {
  const { phase, credit, reload } = useCharacterCredit();
  return (
    <div className={styles.panel}>
      <header className={styles.head}>
        <div className={styles.headText}>
          <h2 className={styles.title}>角色立绘</h2>
          <p className={styles.lead}>
            本插件提供聊天页的角色立绘：它往 chat.stage（宽屏左栏）与 chat.background（窄屏背景层）两个槽位注入立绘，
            模型的署名与渲染方式也都归它。下面是只读信息，没有可以在这里改的设置。
          </p>
          <p className={styles.headMeta}>
            插件 id {entry.id} · v{entry.version}
          </p>
        </div>
        <Badge
          size="sm"
          variant="light"
          color={entry.installed ? "green" : "gray"}
        >
          {entry.installed ? "已安装到当前人物" : "未安装到当前人物"}
        </Badge>
      </header>

      {entry.installed === false && (
        <Alert color="red" title="角色立绘插件没有安装到当前人物">
          没有它聊天页就没有立绘，只剩静态头像。官方核心插件随人物自动安装、不能卸载也不能停用；
          如果这里显示未安装，说明插件目录被改过，请重启服务让核心插件按内置清单补齐。
        </Alert>
      )}

      <CharacterCreditSection phase={phase} credit={credit} onRetry={reload} />
      <RenderSection />
      <RedistributionSection
        phase={phase}
        redistributable={credit?.redistributable ?? null}
      />
    </div>
  );
}

/** 与其它面板一致：命名导出给 registry 用，默认导出留给按默认导入的调用方。 */
export default Live2dPanel;
