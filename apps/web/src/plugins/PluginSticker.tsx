/** 插件图标在列表和窗口标题中复用；固定色的小插画不承担状态指示。 */
const shapes: Record<string, { paint: string; path: string; accent?: string }> = {
  "core-chat": {
    paint: "#98e3ee",
    path: "M5 22C5 12 12 6 24 6s19 6 19 16-8 17-19 17l-3-.3-8 5 .8-7C8 34 5 29 5 22Z",
    accent: "M14 13q4-3 9-3",
  },
  voice: {
    paint: "#ffbaab",
    path: "M12 13C17 6 31 6 36 13Q43 24 36 34Q24 43 12 34Q5 24 12 13Z",
    accent: "M17 14q4-3 8-2",
  },
  proactive: {
    paint: "#ffda86",
    path: "M21 6q3-6 6 0l5 9 10 2q6 1 1 6l-7 7 1 10q1 6-5 3l-8-5-9 5q-5 3-4-3l1-10-7-7q-5-5 1-6l10-2Z",
    accent: "M21 14l2-4",
  },
  "iterative-persona": {
    paint: "#d5baff",
    path: "M24 42Q4 29 4 17C4 5 18 3 24 13 30 3 44 5 44 17Q44 29 24 42Z",
    accent: "M10 16q1-5 6-5",
  },
  live2d: {
    paint: "#a5e7ca",
    path: "M7 19Q4 4 9 5l10 7q5-1 10 0l10-7q5-1 2 14 9 22-17 22T7 19Z",
    accent: "M18 17q4-2 9-1",
  },
  terminal: {
    paint: "#adcaff",
    path: "M5 22a19 17 0 1 1 38 0 19 17 0 1 1-38 0Z",
    accent: "M13 15q4-5 11-5",
  },
  "web:fish-room": {
    paint: "#a4e5d7",
    path: "M4 18 20 5Q24 2 28 5L44 18Q47 22 41 23V36Q41 42 35 42H13Q7 42 7 36V23Q1 22 4 18Z",
    accent: "M12 17 22 9",
  },
  "web:scene-cards": {
    paint: "#9ddde8",
    path: "M5 14Q3 8 10 8H38Q44 8 43 15L41 35Q40 40 34 40H12Q6 40 6 34Z M6 12L24 20L42 12",
    accent: "M12 12H26M12 33H22",
  },
  other: {
    paint: "#ffcf95",
    path: "M8 13q0-5 5-5h6a5 5 0 1 1 10 0h6q5 0 5 5v6a5 5 0 1 1 0 10v6q0 5-5 5H13q-5 0-5-5Z",
    accent: "M13 19v-3q0-3 3-3h3",
  },
};

export function PluginSticker({ id, size = 40 }: { id: string; size?: number }) {
  const shape = Object.hasOwn(shapes, id) ? shapes[id] : shapes.other;
  return (
    <svg width={size} height={size} viewBox="0 0 48 48" aria-hidden="true" focusable="false"
      stroke="#294965" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" fill="none">
      {id === "terminal" && <path d="M9 34l-2 6m32-6 2 6M5 12Q4 4 14 4m29 8Q44 4 34 4" />}
      <path d={shape.path} fill={shape.paint} />
      <path d={shape.accent} stroke="#fff" strokeWidth="2.8" opacity=".85" />
      {id === "voice" && (
        <>
          <path d="M6 23a18 18 0 0 1 36 0" strokeWidth="3" />
          <rect x="3" y="20" width="8" height="14" rx="4" fill="#fff3cc" />
          <rect x="37" y="20" width="8" height="14" rx="4" fill="#fff3cc" />
        </>
      )}
      <g transform={id === "proactive" || id === "live2d" ? "translate(0 3)" : undefined}>
        <path d="M16 21v2m16-2v2" strokeWidth="3.2" />
        <path d="M21 25q3 4 6 0" />
        <path d="M12 26h3m18 0h3" stroke="#ed8690" strokeWidth="2.8" />
      </g>
    </svg>
  );
}
