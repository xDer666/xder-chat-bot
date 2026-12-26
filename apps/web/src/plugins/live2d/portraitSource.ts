import { useLocalStorage } from "@mantine/hooks";

export type PortraitSource = "original" | "local";

/** 仅用户主动选择后才写入本机；未知值一律使用内置原创立绘。 */
export function usePortraitSource(characterId: string) {
  const [stored, setSource] = useLocalStorage<PortraitSource>({
    key: `xder-portrait-source:${characterId}`,
    getInitialValueInEffect: false,
  });
  const source: PortraitSource = stored === "local" ? "local" : "original";
  return [source, setSource] as const;
}
