export const DEFAULT_CHARACTER_ID = "00000000-0000-4000-8000-000000000001";
export const characterHeader = "X-Xder-Character-Id";

let activeCharacterId = DEFAULT_CHARACTER_ID;

export function setActiveCharacterId(id: string) {
  activeCharacterId = id;
}
export function activeCharacter(): string {
  return activeCharacterId;
}

/**
 * Merge character scope into a fetch HeadersInit without dropping caller headers.
 * Pass an explicit character when the caller works for a specific card (plugin
 * panels get theirs from the host) instead of the module-wide active one.
 */
export function withCharacterHeaders(
  init?: HeadersInit,
  characterId: string = activeCharacterId,
): Headers {
  const headers = new Headers(init);
  headers.set(characterHeader, characterId);
  return headers;
}

export function characterQuery(extra?: Record<string, string>): string {
  const search = new URLSearchParams(extra);
  search.set("characterId", activeCharacterId);
  return search.toString();
}
