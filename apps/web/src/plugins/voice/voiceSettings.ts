export const voiceInstructionStorageKey = "xder-voice-instruction";

export const defaultVoiceInstruction = "Speak clearly and naturally.";

const legacyVoiceDescription =
  "A soft, youthful, slightly playful young woman's voice, gentle and a little shy, warm and natural, speaking Mandarin like a close friend on a phone call.";

/** The old voice-design description was never an explicit user preference; with the saved voice, use neutral delivery. */
export function normalizeVoiceInstruction(value: string | null) {
  const trimmed = value?.trim();
  if (!trimmed || trimmed === legacyVoiceDescription)
    return defaultVoiceInstruction;
  return trimmed;
}
