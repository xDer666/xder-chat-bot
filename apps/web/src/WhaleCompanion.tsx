import type { ComponentProps } from "react";
import companionAvatar from "./assets/fatfish-avatar.webp";

export const companionName = "大肥鱼";

export function WhaleCompanion(props: ComponentProps<"img">) {
  return (
    <img
      src={companionAvatar}
      width="32"
      height="32"
      alt=""
      aria-hidden="true"
      draggable={false}
      data-testid="whale-companion"
      {...props}
    />
  );
}
