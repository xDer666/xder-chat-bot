export const furniture = {
  chair: "贝壳椅",
  lamp: "水母灯",
  plant: "海芋盆",
  tea: "茶几",
  radio: "收音机",
  tank: "小鱼缸",
  books: "小书柜",
  whale: "鲸鱼墩",
} as const;

export type Item = keyof typeof furniture;
export const items = Object.keys(furniture) as Item[];
export type Layout = readonly (Item | null)[];

// 从后到前，每排从左到右；中间留一条通道给角色。
const initial: Layout = ["plant", "chair", "lamp", "books", null, "tea", null, null];

export function spot(index: number) {
  return `${index < 4 ? "后" : "前"}排第 ${index % 4 + 1} 格`;
}

export function arrange(layout: Layout, item: Item, destination: number | null): Layout {
  const origin = layout.indexOf(item);
  const next = [...layout];
  if (origin >= 0) next[origin] = destination === null ? null : layout[destination] ?? null;
  if (destination !== null) next[destination] = item;
  return next;
}

function isLayout(value: unknown): value is Layout {
  if (!Array.isArray(value) || value.length !== initial.length) return false;
  const placed = value.filter((item) => item !== null);
  return placed.every((item) => typeof item === "string" && Object.hasOwn(furniture, item))
    && new Set(placed).size === placed.length;
}

function roomKey(characterId: string) {
  return `xder:fish-room:v1:${characterId}`;
}

export type StorageState = "ready" | "invalid" | "unavailable" | "unsaved" | "saved";

export function openRoom(characterId: string): { layout: Layout; status: StorageState } {
  let raw: string | null;
  try {
    raw = localStorage.getItem(roomKey(characterId));
  } catch {
    return { layout: initial, status: "unavailable" };
  }
  if (raw === null) return { layout: initial, status: "ready" };
  try {
    const layout: unknown = JSON.parse(raw);
    if (isLayout(layout)) return { layout, status: "ready" };
  } catch {
    // 不在读取时覆盖无法解析的旧记录。
  }
  return { layout: initial, status: "invalid" };
}

export function saveRoom(characterId: string, layout: Layout): StorageState {
  try {
    localStorage.setItem(roomKey(characterId), JSON.stringify(layout));
    return "saved";
  } catch {
    return "unsaved";
  }
}
