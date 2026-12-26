import { Button, UnstyledButton } from "@mantine/core";
import { useRef, useState } from "react";
import type { KeyboardEvent } from "react";
import { QPanelFrame } from "../../../ui/PanelPrimitives";
import { FishPortrait } from "../../live2d/FishPortrait";
import { Cabin } from "./Cabin";
import { Furniture } from "./Furniture";
import { arrange, furniture, items, openRoom, saveRoom, spot } from "./room";
import type { Item, Layout, StorageState } from "./room";
import styles from "./FishRoom.module.css";

const storageText: Record<StorageState, string> = {
  ready: "布置只保存在当前浏览器，按人物分开。",
  saved: "已保存在当前浏览器，仅此人物可见。",
  invalid: "旧布置无法读取。暂显初始布置，改动后会覆盖旧记录。",
  unavailable: "无法读取本地存储，仍可在本页布置。",
  unsaved: "未保存，离开后本次布置会丢失。",
};

export default function FishRoomPanel({ characterId }: { characterId: string }) {
  return <Room key={characterId} characterId={characterId} />;
}

function Room({ characterId }: { characterId: string }) {
  const [{ layout, status }, setRoom] = useState(() => openRoom(characterId));
  const [selected, select] = useState<Item | null>(null);
  const [history, setHistory] = useState<Layout[]>([]);
  const [feedback, setFeedback] = useState("");
  const places = useRef<(HTMLButtonElement | null)[]>([]);
  const placed = selected !== null && layout.includes(selected);

  function apply(next: Layout, message: string) {
    setRoom({ layout: next, status: saveRoom(characterId, next) });
    select(null);
    setFeedback(message);
  }

  function place(item: Item, index: number | null) {
    const name = furniture[item];
    const displaced = index === null ? null : layout[index];
    const message = index === null ? `收起了${name}`
      : !displaced ? `${name}已放在${spot(index)}`
      : placed ? `${name}和${furniture[displaced]}已互换`
      : `放下${name}，收起了${furniture[displaced]}`;
    setHistory([...history.slice(-29), layout]);
    apply(arrange(layout, item, index), message);
  }

  function undo() {
    const previous = history.at(-1);
    if (!previous) return;
    setHistory(history.slice(0, -1));
    apply(previous, "已撤销上一步");
  }

  function choose(item: Item | null, keyboard = false) {
    const next = selected === item ? null : item;
    select(next);
    setFeedback("");
    if (keyboard && next) {
      const target = layout.indexOf(next);
      places.current[target < 0 ? layout.indexOf(null) : target]?.focus();
    }
  }

  function moveFocus(event: KeyboardEvent<HTMLButtonElement>, index: number) {
    const col = index % 4;
    const offset = event.key === "ArrowUp" ? -4 : event.key === "ArrowDown" ? 4
      : event.key === "ArrowLeft" && col > 0 ? -1 : event.key === "ArrowRight" && col < 3 ? 1 : 0;
    if (!offset) return;
    event.preventDefault();
    places.current[index + offset]?.focus();
  }

  return (
    <QPanelFrame className={styles.room}>
      <div className={styles.layout}>
        <div className={styles.stage} role="group" aria-label="小屋里的位置">
          <Cabin />
          <FishPortrait className={styles.resident} walking={false}
            expression={selected ? "curious" : feedback ? "happy" : "idle"} />
          <div className={styles.places}>
            {layout.map((item, index) => {
              const current = !!item && item === selected;
              const name = item ? furniture[item] : "空位";
              const action = !selected ? "" : current ? "取消选择"
                : !item ? `放下${furniture[selected]}` : placed ? "互换" : "替换并收起原物";
              return (
                <UnstyledButton key={index} className={styles.place}
                  ref={(node) => { places.current[index] = node; }}
                  aria-label={[spot(index), name, action].filter(Boolean).join("，")}
                  aria-pressed={current} aria-disabled={!selected && !item}
                  tabIndex={item || selected ? 0 : -1}
                  data-target={selected && !item ? "" : undefined}
                  onKeyDown={(event) => moveFocus(event, index)}
                  onClick={() => {
                    if (selected && !current) place(selected, index);
                    else if (item) choose(item);
                  }}>
                  {item ? <Furniture key={item} item={item} /> : selected && <span aria-hidden="true">+</span>}
                </UnstyledButton>
              );
            })}
          </div>
        </div>
        <div className={styles.tools}>
          <div className={styles.actions}>
            <strong>{selected ? furniture[selected] : "布置小屋"}</strong>
            {selected && <Button size="compact-sm" variant="subtle" onClick={() => choose(null)}>取消</Button>}
            {placed && selected && <Button size="compact-sm" variant="light" onClick={() => place(selected, null)}>收起</Button>}
            <Button size="compact-sm" variant="default" disabled={!history.length} onClick={undo}>撤销</Button>
          </div>
          <div className={styles.hint} role="status">
            {selected
              ? placed ? "点空位移动，点另一件家具互换。" : "点空位放下，点家具替换并收起原物。"
              : feedback || "点屋里或下方的家具，再选位置。"}
          </div>
          <div className={styles.tray} role="group" aria-label="家具箱">
            {items.map((item) => {
              const inside = layout.includes(item);
              return (
                <UnstyledButton key={item} className={styles.tile} aria-pressed={item === selected}
                  aria-label={`${furniture[item]}，${inside ? "已摆放" : "已收纳"}`}
                  onClick={(event) => choose(item, event.detail === 0)}>
                  <Furniture item={item} />
                  {furniture[item]}
                  {inside && <span className={styles.check} aria-hidden="true">✓</span>}
                </UnstyledButton>
              );
            })}
          </div>
          <div className={styles.storage} role="status" data-warning={status !== "ready" && status !== "saved"}>
            {storageText[status]}
            {status === "unsaved" && (
              <Button size="compact-sm" variant="light" onClick={() => setRoom({ layout, status: saveRoom(characterId, layout) })}>
                重试保存
              </Button>
            )}
          </div>
        </div>
      </div>
    </QPanelFrame>
  );
}
