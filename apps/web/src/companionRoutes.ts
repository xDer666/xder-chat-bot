export const companionHref = "/companions/dafeiyu";

export const sessionHref = (id: string) =>
  `${companionHref}/sessions/${encodeURIComponent(id)}`;
