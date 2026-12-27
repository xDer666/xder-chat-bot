import { lazy, Suspense } from "react";
import type { CharacterSlotProps } from "../slots/types";
import { BedroomBackground } from "./BedroomBackground";

const LocalPortrait = lazy(async () => ({
  default: (await import("./Stage")).CharacterPortrait,
}));

export default function Live2dSlot({ mode }: CharacterSlotProps) {
  // 背景和角色同时挂载；场景本身不下载模型，也不创建第二个 WebGL 画布。
  if (mode === "background") return <BedroomBackground />;
  return (
    <Suspense fallback={null}>
      <LocalPortrait />
    </Suspense>
  );
}
