import { createContext, useContext } from "react";
import type { ReactNode } from "react";
import type { CharacterState } from "@xder/live2d-stage";

export interface CharacterStageVisualState {
  /** 脱敏的角色状态，不携带正文、草稿或会话 id。 */
  state: CharacterState;
  /** 没有可用 PCM 时也用它触发内置普通说话动画。 */
  talking: boolean;
  /** 0..1 的 PCM RMS 嘴型强度；无 PCM 时为 0。 */
  lipSync: number;
}

const DEFAULT_VISUAL_STATE: CharacterStageVisualState = {
  state: "idle",
  talking: false,
  lipSync: 0,
};

const CharacterStageVisualContext = createContext<CharacterStageVisualState>(
  DEFAULT_VISUAL_STATE,
);

export function CharacterStageVisualProvider({
  value,
  children,
}: {
  value: CharacterStageVisualState;
  children: ReactNode;
}) {
  return (
    <CharacterStageVisualContext.Provider value={value}>
      {children}
    </CharacterStageVisualContext.Provider>
  );
}

export function useCharacterStageVisualState(): CharacterStageVisualState {
  return useContext(CharacterStageVisualContext);
}
