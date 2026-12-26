import type { ComponentProps } from "react";

const paths = {
  home: "m3 10 9-7 9 7v9a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2z M9 21v-7h6v7",
  back: "m15 6-6 6 6 6",
  next: "m9 6 6 6-6 6",
  more: "M5 12h.01 M12 12h.01 M19 12h.01",
  send: "M21 3 10 14 M21 3l-7 18-4-7-7-4z",
  settings:
    "M4 7h6m4 0h6M4 17h10m4 0h2 M14 7a2 2 0 1 1-4 0 2 2 0 0 1 4 0z M18 17a2 2 0 1 1-4 0 2 2 0 0 1 4 0z",
  history:
    "M4 6a2 2 0 0 1 2-2h12a2 2 0 0 1 2 2v12a2 2 0 0 1-2 2H6a2 2 0 0 1-2-2z M9 4v16 M12 8h4 M12 12h4",
  plus: "M12 5v14 M5 12h14",
  message:
    "M5 5h14a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-8l-5 4v-4H5a2 2 0 0 1-2-2V7a2 2 0 0 1 2-2z",
  phone:
    "M5 4h4l2 5-2.5 1.5a11 11 0 0 0 5 5L15 13l5 2v4a2 2 0 0 1-2 2A16 16 0 0 1 3 6a2 2 0 0 1 2-2z",
  mic: "M12 4a3 3 0 0 1 3 3v5a3 3 0 0 1-6 0V7a3 3 0 0 1 3-3z M5 11a7 7 0 0 0 14 0 M12 18v3 M8 21h8",
  micOff:
    "M9 9v3a3 3 0 0 0 5 2.2 M15 11V7a3 3 0 0 0-5.2-2.1 M5 11a7 7 0 0 0 11.5 5.3 M19 11a7 7 0 0 1-.5 2.5 M12 18v3 M8 21h8 M4 4l16 16",
  keyboard:
    "M4 6h16a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H4a2 2 0 0 1-2-2V8a2 2 0 0 1 2-2z M6 10h.01 M10 10h.01 M14 10h.01 M18 10h.01 M8 14h8",
  person: "M16 8a4 4 0 1 1-8 0 4 4 0 0 1 8 0 M5 21v-2a7 5 0 0 1 14 0v2",
  storage:
    "M4 6c0-1.7 3.6-3 8-3s8 1.3 8 3-3.6 3-8 3-8-1.3-8-3z M4 6v12c0 1.7 3.6 3 8 3s8-1.3 8-3V6 M4 12c0 1.7 3.6 3 8 3s8-1.3 8-3",
  sun: "M12 2v2m0 16v2M4.93 4.93l1.42 1.42m11.3 11.3 1.42 1.42M2 12h2m16 0h2M4.93 19.07l1.42-1.42m11.3-11.3 1.42-1.42M16 12a4 4 0 1 1-8 0 4 4 0 0 1 8 0z",
  moon: "M20.9 13.35A9 9 0 1 1 10.65 3.1a7 7 0 0 0 10.25 10.25z",
  system:
    "M4 5h16a1 1 0 0 1 1 1v10a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V6a1 1 0 0 1 1-1z M12 17v4 M8 21h8",
  down: "M12 4v15 M6 13l6 6 6-6",
  stop: "M7 7h10v10H7z",
  close: "m6 6 12 12 M18 6 6 18",
  alert: "M12 8v4 M12 16h.01 M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0z",
} as const;

export function Icon({
  name,
  ...props
}: ComponentProps<"svg"> & { name: keyof typeof paths }) {
  return (
    <svg
      aria-hidden="true"
      focusable="false"
      viewBox="0 0 24 24"
      width="20"
      height="20"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.7"
      strokeLinecap="round"
      strokeLinejoin="round"
      {...props}
    >
      <path
        d={paths[name]}
        fill={name === "stop" ? "currentColor" : undefined}
      />
    </svg>
  );
}
