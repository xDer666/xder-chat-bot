import { lazy, Suspense, useEffect, useState } from "react";
import { useReducedMotion } from "motion/react";
import type { CharacterSlotProps } from "../slots/types";
import { FishPortrait } from "./FishPortrait";
import type { PortraitExpression, PortraitMotion } from "./FishPortrait";
import { usePortraitSource } from "./portraitSource";
import styles from "./stage.module.css";

// 默认路径不加载 Live2D 运行时、模型描述或贴图。
const LocalPortrait = lazy(async () => ({
  default: (await import("./Stage")).CharacterPortrait,
}));

export default function Live2dSlot({ mode, characterId }: CharacterSlotProps) {
  const [source] = usePortraitSource(characterId);
  const reduceMotion = useReducedMotion();
  const [motion, setMotion] = useState<PortraitMotion>("idle");

  useEffect(() => {
    if (reduceMotion || mode !== "stage") {
      setMotion("idle");
      return;
    }
    const sequence: PortraitMotion[] = ["idle", "wave", "happy", "walk", "talking"];
    let index = 0;
    const timer = window.setInterval(() => {
      index = (index + 1) % sequence.length;
      const next = sequence[index];
      if (next) setMotion(next);
    }, 4200);
    return () => window.clearInterval(timer);
  }, [mode, reduceMotion]);

  const expression: PortraitExpression =
    motion === "happy" ? "happy" : motion === "wave" ? "curious" : motion === "walk" ? "shy" : "idle";
  const walking = motion === "walk" ? true : motion === "idle" ? undefined : false;
  const original = (
    <div className={styles.root} data-mode={mode} data-portrait="original" data-motion={motion} aria-hidden="true">
      <FishPortrait className={styles.original} motion={motion} expression={expression} talking={motion === "talking"} walking={walking} />
    </div>
  );
  if (source === "original") return original;
  return (
    <Suspense fallback={original}>
      <LocalPortrait mode={mode} bottomBleedRatio={mode === "stage" ? 0.08 : 0} expression={expression} talking={motion === "talking"} />
    </Suspense>
  );
}
