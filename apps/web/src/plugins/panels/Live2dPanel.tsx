import { Badge, Button, Skeleton } from "@mantine/core";
import type { PluginEntry } from "@xder/contracts";
import { useEffect, useState, type ReactNode } from "react";
import {
  fetchCharacterCredit,
  type CharacterCredit,
} from "../../character/live2d";
import { QPanelDetails, QPanelFrame, QPanelSection } from "../../ui/PanelPrimitives";
import styles from "./Live2dPanel.module.css";
import ui from "./Panel.module.css";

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
      <dt>{term}</dt>
      <dd>{children}</dd>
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
    <QPanelSection
      title="角色形象"
      description="署名与许可来自当前模型的描述文件。"
      actions={
        <Button size="xs" variant="default" disabled={phase === "loading"} onClick={onRetry}>
          立即刷新
        </Button>
      }
    >
      {phase === "loading" && (
        <div className={ui.stack} role="status" aria-live="polite">
          <p className={ui.note}>正在读取角色形象信息…</p>
          <Skeleton height={92} radius="md" />
        </div>
      )}

      {phase === "missing" && (
        <div className={styles.missing} role="status">
          <p>无法读取数据目录 live2d/ 下的描述文件，聊天页会改用原创立绘。</p>
          <Button size="xs" variant="default" onClick={onRetry}>
            重新读取
          </Button>
        </div>
      )}

      {phase === "ready" && credit !== null && (
        <>
          <dl className={`${styles.list} ${styles.summaryList}`}>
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
          </dl>
          <QPanelDetails summary="署名与许可详情" bodyClassName={styles.detailBody}>
            <dl className={styles.list}>
              <Row term="许可全文">{credit.licenseText}</Row>
            </dl>
            {credit.shortCredit ? (
              <p className={ui.note}>聊天页短署名：{credit.shortCredit}</p>
            ) : null}
            {credit.attributionNote ? (
              <p className={ui.note}>{credit.attributionNote}</p>
            ) : null}
            <p className={ui.note}>描述文件 ID：{credit.id} · 数据目录 live2d/</p>
          </QPanelDetails>
        </>
      )}
    </QPanelSection>
  );
}
/**
 * 渲染：技术细节默认折叠，避免把运行时实现误当成可编辑配置。
 */
function RenderSection() {
  return (
    <QPanelDetails summary="渲染实现 · 只读" bodyClassName={styles.detailBody}>
      <dl className={styles.list}>
        <Row term="渲染栈">
          pixi.js + pixi-live2d-display-mulmotion（Cubism 4 UMD）。当前模型需要 49 个裁剪遮罩，超过官方 0.4.0 的 36 个上限；mulmotion 支持 999 个，可避免脸部黑块。
        </Row>
        <Row term="贴图分辨率">2048 · 使用模型自带的 textures-2048 贴图，不额外生成或压缩。</Row>
        <Row term="运行时脚本">依次加载 Cubism Core、pixi、cubism4，页面内共用。优先读取 live2d/runtime/，缺失时回退 CDN。</Row>
        <Row term="加载失败时">聊天页改用原创立绘。</Row>
      </dl>
      <p className={ui.note}>画布由聊天页提供：宽屏用 chat.stage，窄屏用 chat.background。分辨率和图层由模型决定。</p>
    </QPanelDetails>
  );
}
/**
 * 分发状态来自描述文件；状态读不到时只呈现缺失，不替作者下结论。
 */
function RedistributionSection({
  phase,
  redistributable,
}: {
  phase: CreditPhase;
  redistributable: boolean | null;
}) {
  return (
    <QPanelSection
      title="使用与分发"
      actions={
        phase === "ready" && redistributable !== null ? (
          <Badge size="sm" variant="light" color={redistributable ? "gray" : "orange"}>
            {redistributable ? "描述文件：可再分发" : "描述文件：禁止再分发"}
          </Badge>
        ) : (
          <span className={ui.note}>许可状态待读取</span>
        )
      }
    >
      {phase === "missing" ? (
        <p className={ui.note}>无法读取描述文件，请向作者确认许可。</p>
      ) : null}
      {phase === "ready" && redistributable === false ? (
        <p className={ui.note}>当前模型仅限本机加载，必须显示署名。更换机器时请自行向作者获取模型。</p>
      ) : null}
      {phase === "ready" && redistributable === true ? (
        <p className={ui.note}>描述文件标明可再分发，具体条件以作者说明为准。</p>
      ) : null}
      <QPanelDetails summary="文件位置与固定限制" bodyClassName={styles.detailBody}>
        <p className={ui.note}>模型和三个运行时脚本保存在服务数据目录 live2d/（Windows：%LOCALAPPDATA%\XDerChatBot\live2d\）。这些文件不进仓库，也不随插件分发。此处不提供导出、打包或下载。</p>
      </QPanelDetails>
    </QPanelSection>
  );
}
// 面板只读人物立绘状态，不消费插件条目；保留 props 类型导出供注册表使用。
export function Live2dPanel() {
  const { phase, credit, reload } = useCharacterCredit();
  return (
    <QPanelFrame className={ui.panel}>
      <CharacterCreditSection phase={phase} credit={credit} onRetry={reload} />
      <RedistributionSection
        phase={phase}
        redistributable={credit?.redistributable ?? null}
      />
      <RenderSection />
    </QPanelFrame>
  );
}
/** 与其它面板一致：命名导出给 registry 用，默认导出留给按默认导入的调用方。 */
export default Live2dPanel;
