import { useEffect, useRef, useState } from "react";
import {
  Live2DStage,
  describeError,
  loadCharacterModelFromUrl,
  type LoadedCharacterModel,
} from "@xder/live2d-stage";
// 描述文件地址、运行时脚本与短署名格式都留在宿主的 character/live2d.ts：那里是服务端
// 只读路由（/api/v1/live2d/*）的唯一入口，插件复用同一份，避免出现第二套模型加载逻辑。
import { DESCRIPTOR_URL, compactCredit, ensureStageRuntime } from "../../character/live2d";
import { bindSceneGaze } from "./sceneGaze";
import { useCharacterStageVisualState } from "./stageContext";
import styles from "./stage.module.css";

export interface CharacterPortraitProps {
  /** 表情名（对应 model3.json 里的 Name）；null 或省略表示默认表情。 */
  expression?: string | null;
  /**
   * 预留：角色正在说话。
   *
   * 有 PCM 时由舞台的 ParamMouthOpenY 安全驱动基础嘴型；没有 PCM 时使用 talking
   * 触发普通说话回退动画。这个开关也会保留在容器的 data-talking 上供样式使用。
   */
  talking?: boolean;
}

type PortraitPhase = "loading" | "live" | "unavailable";

/** 只在角色层挂载一个画布。宿主尺寸变化由 Live2DStage 的 ResizeObserver 处理。 */
export function CharacterPortrait({
  expression = null,
  talking = false,
}: CharacterPortraitProps) {
  const visual = useCharacterStageVisualState();
  const hostRef = useRef<HTMLDivElement | null>(null);
  const stageRef = useRef<Live2DStage | null>(null);
  const [phase, setPhase] = useState<PortraitPhase>("loading");
  const [credit, setCredit] = useState<string>("");

  useEffect(() => {
    const host = hostRef.current;
    if (!host) return;

    let cancelled = false;
    let stage: Live2DStage | null = null;
    let loaded: LoadedCharacterModel | null = null;
    let unbindGaze: (() => void) | undefined;

    const release = () => {
      unbindGaze?.();
      unbindGaze = undefined;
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
          console.info(`[character] 模型署名：${model.attribution.text}`);
        }
        // 完整署名在模型库的当前条目展示。角标采用显式的本地约定：attribution.note
        // 必须单独一行写明下列要求，不从再分发限制或许可正文推断。
        const requiresOnScreenCredit = /^\s*必须在画面内署名[。.]?\s*$/m.test(
          model.attribution.note ?? "",
        );
        setCredit(requiresOnScreenCredit ? compactCredit(model.attribution.author) : "");

        const next = new Live2DStage({
          runtime,
          model: model.model,
          framing: host.closest('[data-desktop-mode="companion"]') ? "desktop" : "portrait",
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

        unbindGaze = bindSceneGaze(next);
        stageRef.current = next;
        setPhase("live");
      } catch (error) {
        release();
        if (cancelled) return;
        const summary = describeError(error);
        console.warn(
          `[character] Live2D 立绘不可用，保留场景背景（${summary.code}）：${summary.message}`,
          summary.hint,
        );
        setPhase("unavailable");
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

  useEffect(() => {
    const stage = stageRef.current;
    if (phase !== "live" || !stage) return;
    try {
      stage.setCharacterState(visual.state);
      stage.setLipSync(visual.lipSync, visual.talking);
    } catch {
      // The portrait is decorative; a late unmount must not affect chat.
    }
  }, [phase, visual.lipSync, visual.state, visual.talking]);

  const effectiveTalking = talking || visual.talking;

  return (
    <div
      className={styles.root}
      data-mode="stage"
      data-live2d={phase}
      data-talking={effectiveTalking ? "true" : "false"}
      aria-hidden="true"
    >
      {/* 舞台的 canvas 挂在这里；模型就绪前它不占位也不可见。 */}
      <div ref={hostRef} className={styles.canvasHost} />
      {phase === "live" && credit ? <p className={styles.credit}>{credit}</p> : null}
    </div>
  );
}
