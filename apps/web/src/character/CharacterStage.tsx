import { useEffect, useRef, useState } from "react";
import type { CSSProperties } from "react";
import {
  Live2DStage,
  describeError,
  loadCharacterModelFromUrl,
  type LoadedCharacterModel,
} from "@xder/live2d-stage";
import { WhaleCompanion } from "../WhaleCompanion";
import { STAGE_BOTTOM_BLEED_RATIO } from "./layout";
import { DESCRIPTOR_URL, compactCredit, ensureStageRuntime } from "./live2d";
import styles from "./CharacterStage.module.css";

/**
 * 立绘出现在聊天页的两种位置。
 *
 * - `stage`：宽屏左栏的立绘舞台（全身构图、底部对齐、水平居中、允许底部轻微出血）。
 * - `background`：窄屏时降级为消息区背后的水印层（居中偏上、低不透明度、不接收指针事件）。
 */
export type CharacterStageMode = "stage" | "background";

/** 构图。目前只有 `full`（全身），预留给以后按模型增加半身等构图。 */
export type CharacterFraming = "full";

export interface CharacterStageProps {
  mode: CharacterStageMode;
  /** 默认 `full`。 */
  framing?: CharacterFraming;
  /**
   * 仅 `stage` 模式生效：底部出血比例（相对舞台高度，0–1）。
   * 0.08 表示脚站到画面下沿之外 8% 高度。默认 STAGE_BOTTOM_BLEED_RATIO。
   */
  bottomBleedRatio?: number;
  /** 表情名（对应 model3.json 里的 Name）；null 或省略表示默认表情。 */
  expression?: string | null;
  /**
   * 预留：角色正在说话。
   *
   * 模型的 LipSync 参数（ParamMouthOpenY）还没接入，所以这个开关目前只作为状态标记
   * （容器上的 data-talking），不改变任何渲染行为。
   */
  talking?: boolean;
}

/**
 * 立绘当前渲染的是真实模型还是静态兜底。
 *
 * `loading` 期间先显示静态头像，模型就绪后才切到 Live2D 画布；任何一步失败都停在
 * `static`，所以聊天页永远不会因为没有模型而白屏。
 */
type CharacterStagePhase = "loading" | "live" | "static";

/**
 * 角色立绘的容器。**对外接口是稳定的**：布局与 props 由 App.tsx / ChatPane 使用，
 * 内部由 packages/live2d-stage 渲染真实模型，失败时回退到静态头像。
 *
 * 布局约定（细节见 CharacterStage.module.css）：
 * - 容器自己负责位置、尺寸与裁切，`mode` 决定用哪套定位规则；
 * - 立绘本体（canvas 或静态图）铺满容器、底部对齐、水平居中，`bottomBleedRatio` 只改
 *   本体盒子比容器高多少（超出画面下沿的部分由容器裁掉）；
 * - 整个组件是装饰层：`pointer-events: none` + `aria-hidden`，不参与交互。
 *   以后不要在容器里放可点击控件。
 */
export function CharacterStage({
  mode,
  framing = "full",
  bottomBleedRatio = STAGE_BOTTOM_BLEED_RATIO,
  expression = null,
  talking = false,
}: CharacterStageProps) {
  // 只有舞台态允许出血；背景水印永远留在消息区内部。
  const bleed = mode === "stage" ? clampBleed(bottomBleedRatio) : 0;
  const hostRef = useRef<HTMLDivElement | null>(null);
  const stageRef = useRef<Live2DStage | null>(null);
  const [phase, setPhase] = useState<CharacterStagePhase>("loading");
  // 不可再分发的模型必须在界面上署名；这里的短署名同样来自描述文件。
  // 完整署名（模型名、作者、来源、许可全文）在「插件管理 → 基础对话 → 关于角色形象」里。
  const [credit, setCredit] = useState<string>("");

  // 加载与释放只在挂载 / 卸载时发生。换 mode 或换构图不重建 canvas：舞台用
  // ResizeObserver 自适应容器尺寸，重建会闪一下并重新下载十几兆模型。
  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    let cancelled = false;
    let stage: Live2DStage | null = null;
    let loaded: LoadedCharacterModel | null = null;

    const release = () => {
      // 舞台默认接管模型生命周期；model.dispose() 是幂等的第二道保险。
      stage?.dispose();
      stage = null;
      loaded?.dispose();
      loaded = null;
    };

    void (async () => {
      try {
        const runtime = await ensureStageRuntime();
        if (cancelled) return;

        const model = await loadCharacterModelFromUrl(DESCRIPTOR_URL, {
          runtime,
          usage: "local",
        });
        if (cancelled) {
          model.dispose();
          return;
        }
        loaded = model;
        for (const warning of model.warnings) {
          console.info(`[character] ${warning}`);
        }
        if (model.attribution.required) {
          // 舞台是 aria-hidden 装饰层：这里放一行给眼睛看的短署名，完整署名在插件面板的
          // 「关于角色形象」区块里可读，同时留一条日志便于排查。
          console.info(`[character] 模型署名：${model.attribution.text}`);
          setCredit(compactCredit(model.attribution.author));
        }

        const next = new Live2DStage({
          runtime,
          model: model.model,
          expressions: model.expressions,
          idleGroup: model.idleGroup,
          // 装饰层：运行时故障记 warning，不往控制台刷 error。
          onError: (error) => {
            console.warn(`[character] Live2D 运行时错误：${describeError(error).message}`);
          },
          onLog: (message) => console.debug(`[character] ${message}`),
        });
        stage = next;

        await next.mount(host);
        if (cancelled) return;
        await next.playIdle();
        if (cancelled) return;

        stageRef.current = next;
        setPhase("live");
      } catch (error) {
        release();
        if (cancelled) return;
        const summary = describeError(error);
        // 不能白屏：回退静态头像，并把原因留在控制台。
        console.warn(
          `[character] Live2D 立绘不可用，已回退静态头像（${summary.code}）：${summary.message}`,
          summary.hint,
        );
        setPhase("static");
      }
    })();

    return () => {
      cancelled = true;
      if (stageRef.current === stage) stageRef.current = null;
      release();
    };
  }, []);

  // 表情是可选能力：模型没有这个表情时只记 warning，立绘照常显示。
  useEffect(() => {
    const stage = stageRef.current;
    if (phase !== "live" || !stage) return;
    void stage.setExpression(expression ?? null).catch((error: unknown) => {
      const summary = describeError(error);
      console.warn(`[character] 设置表情失败（${summary.code}）：${summary.message}`, summary.hint);
    });
  }, [expression, phase]);

  return (
    <div
      className={styles.root}
      data-mode={mode}
      data-framing={framing}
      data-live2d={phase}
      data-talking={talking ? "true" : "false"}
      style={{ "--character-bleed": bleed } as CSSProperties}
      aria-hidden="true"
    >
      {/* 舞台的 canvas 挂在这里；模型就绪前它不占位也不可见。 */}
      <div ref={hostRef} className={styles.canvasHost} />
      {/* 舞台右下角的短署名：不可聚焦、不接收指针事件；完整署名在插件面板里。 */}
      {phase === "live" && credit ? <p className={styles.credit}>{credit}</p> : null}
      {phase === "live" ? null : <WhaleCompanion className={styles.figure} />}
    </div>
  );
}

/** 出血比例只接受 0–1，避免传错把立绘整个推出画面。 */
function clampBleed(value: number) {
  if (!Number.isFinite(value)) return STAGE_BOTTOM_BLEED_RATIO;
  return Math.min(Math.max(value, 0), 1);
}
