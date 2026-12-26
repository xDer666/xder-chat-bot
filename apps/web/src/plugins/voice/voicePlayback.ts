import { useEffect, useRef, useSyncExternalStore } from "react";
import { voiceAudioUrl } from "./voiceApi";

export type VoicePlaybackOutcome = "ended" | "stopped" | "blocked" | "failed";
export type VoicePlaybackStatus =
  "idle" | "loading" | "playing" | "paused" | "blocked" | "error";

function playbackFailure(error: unknown): "blocked" | "failed" {
  const name = error instanceof DOMException ? error.name : "";
  return name === "NotAllowedError" || name === "SecurityError"
    ? "blocked"
    : "failed";
}

export interface VoicePlaybackTarget {
  messageId: string;
  audioId: string;
  durationMs: number;
}

export interface VoicePlaybackSnapshot {
  status: VoicePlaybackStatus;
  positionMs: number;
  durationMs: number;
}

type Listener = () => void;

// One short silent clip unlocks the same media element for the reply that
// finishes after the recording click (notably on mobile Safari).
const unlockClip =
  "data:audio/wav;base64,UklGRiYAAABXQVZFZm10IBAAAAABAAEAQB8AAIA+AAACABAAZGF0YQIAAAAAAA==";

function clamp(value: number, min: number, max: number) {
  return Math.min(Math.max(value, min), max);
}

function sameSnapshot(
  left: VoicePlaybackSnapshot | undefined,
  right: VoicePlaybackSnapshot,
) {
  return (
    left !== undefined &&
    left.status === right.status &&
    left.positionMs === right.positionMs &&
    left.durationMs === right.durationMs
  );
}

/**
 * One media element for every voice bubble. Manual plays, scrubs and the
 * post-reply autoplay all go through these methods, so there is only one
 * volume path and one set of playing indicators.
 */
export class VoicePlayback {
  private audio: HTMLAudioElement | null = null;
  private listeners = new Set<Listener>();
  private snapshots = new Map<string, VoicePlaybackSnapshot>();
  private currentId: string | null = null;
  private sourceId: string | null = null;
  private status: VoicePlaybackStatus = "idle";
  private wantsPlay = false;
  private positionMs = 0;
  private durationMs = 0;
  private pendingSeekMs: number | null = null;
  private seekTargetMs: number | null = null;
  private finishPlayback: ((outcome: VoicePlaybackOutcome) => void) | null =
    null;
  private frame: number | null = null;
  private requestSerial = 0;
  private unlocking = false;

  subscribe = (listener: Listener) => {
    this.listeners.add(listener);
    return () => {
      this.listeners.delete(listener);
    };
  };

  getSnapshot = (
    messageId: string,
    fallbackDurationMs: number,
  ): VoicePlaybackSnapshot => {
    const active = this.currentId === messageId;
    const next: VoicePlaybackSnapshot = active
      ? {
          status: this.status,
          positionMs: this.positionMs,
          durationMs: this.durationMs,
        }
      : {
          status: "idle",
          positionMs: 0,
          durationMs: Math.max(0, fallbackDurationMs),
        };
    const previous = this.snapshots.get(messageId);
    if (sameSnapshot(previous, next)) return previous!;
    this.snapshots.set(messageId, next);
    return next;
  };

  private notify() {
    for (const listener of this.listeners) listener();
  }

  private ensureAudio() {
    if (this.audio) return this.audio;
    const audio = new Audio();
    audio.preload = "auto";
    audio.addEventListener("loadedmetadata", this.syncDuration);
    audio.addEventListener("durationchange", this.syncDuration);
    audio.addEventListener("playing", this.handlePlaying);
    audio.addEventListener("waiting", this.handleWaiting);
    audio.addEventListener("timeupdate", this.syncPosition);
    audio.addEventListener("seeked", this.handleSeeked);
    audio.addEventListener("ended", this.handleEnded);
    audio.addEventListener("error", this.handleError);
    this.audio = audio;
    return audio;
  }

  /** Call from a click/tap handler before starting a recording when the player has not been used yet. */
  unlock() {
    if (this.unlocking || this.wantsPlay) return;
    // A paused bubble may already be unlocked by its own tap. Never replace
    // its source just because a new text message is being sent.
    if (
      this.currentId &&
      (this.status === "playing" ||
        this.status === "loading" ||
        this.status === "paused")
    )
      return;
    const audio = this.ensureAudio();
    this.invalidateRequest();
    this.finishPlayback?.("stopped");
    this.finishPlayback = null;
    this.pendingSeekMs = null;
    this.seekTargetMs = null;
    if (this.currentId !== null) {
      this.currentId = null;
      this.status = "idle";
      this.positionMs = 0;
      this.notify();
    }
    // The picker clip replaces the element's source, so a later retry of the
    // same message must not mistake the old sourceId for the real WAV.
    this.sourceId = null;
    this.unlocking = true;
    audio.src = unlockClip;
    const finish = () => {
      this.unlocking = false;
      if (this.sourceId || this.currentId) return;
      audio.pause();
      audio.removeAttribute("src");
      audio.load();
    };
    try {
      audio.play().then(finish, finish);
    } catch {
      finish();
    }
  }

  /** Starts this message from its beginning, whether or not the button or a reply triggered it. */
  playFromStart(target: VoicePlaybackTarget): Promise<VoicePlaybackOutcome> {
    return this.startPlayback(target, 0, true);
  }

  toggle(target: VoicePlaybackTarget) {
    const activeHere = this.currentId === target.messageId;
    if (activeHere && this.wantsPlay) {
      // Pause is a stop for voice messages: the next press replays from 0:00.
      this.pauseAndReset();
      return;
    }
    if (activeHere && this.status === "paused") {
      // A scrub while paused is an explicit position selection; honour it.
      void this.startPlayback(target, this.positionMs, false);
      return;
    }
    void this.startPlayback(target, 0, true);
  }

  private beginSeek(audio: HTMLAudioElement, targetMs: number) {
    const target = clamp(targetMs, 0, this.actualDurationMs());
    this.positionMs = target;
    this.pendingSeekMs = null;
    if (audio.readyState < HTMLMediaElement.HAVE_METADATA) {
      this.pendingSeekMs = target;
      this.seekTargetMs = null;
      return;
    }
    if (audio.seeking || Math.abs(audio.currentTime * 1000 - target) >= 1) {
      this.seekTargetMs = target;
      try {
        audio.currentTime = target / 1000;
      } catch {
        this.seekTargetMs = null;
        this.pendingSeekMs = target;
      }
      return;
    }
    this.seekTargetMs = null;
    this.positionMs = Math.round(audio.currentTime * 1000);
  }

  /** Moves the playhead without changing whether playback is running. */
  seek(target: VoicePlaybackTarget, positionMs: number) {
    const position = Math.max(0, positionMs);
    const activeHere = this.currentId === target.messageId;
    if (!activeHere || this.status === "error") {
      this.prepare(target, position);
      return;
    }
    const audio = this.ensureAudio();
    this.beginSeek(audio, position);
    this.notify();
  }

  /** Stops the shared player. The promise from an automatic play settles as "stopped". */
  stop() {
    this.pauseAndReset();
  }

  /** Called when the chat view itself unmounts. */
  release() {
    this.pauseAndReset();
    this.sourceId = null;
    const audio = this.audio;
    if (!audio) return;
    audio.removeAttribute("src");
    audio.load();
  }

  private prepare(target: VoicePlaybackTarget, positionMs: number) {
    const audio = this.ensureAudio();
    this.invalidateRequest();
    this.finishPlayback?.("stopped");
    this.finishPlayback = null;
    this.wantsPlay = false;
    this.currentId = target.messageId;
    this.status = "paused";
    this.durationMs = Math.max(0, target.durationMs);
    this.positionMs = clamp(positionMs, 0, this.durationMs || positionMs);
    this.pendingSeekMs = null;
    this.seekTargetMs = null;
    if (this.sourceId !== target.messageId || audio.error) {
      this.sourceId = target.messageId;
      audio.pause();
      audio.src = voiceAudioUrl(target.audioId);
      audio.load();
    } else if (audio.readyState >= HTMLMediaElement.HAVE_METADATA) {
      this.beginSeek(audio, this.positionMs);
    } else {
      this.pendingSeekMs = this.positionMs;
    }
    this.notify();
  }

  private startPlayback(
    target: VoicePlaybackTarget,
    positionMs: number,
    fromBeginning: boolean,
  ): Promise<VoicePlaybackOutcome> {
    const audio = this.ensureAudio();
    this.invalidateRequest();
    this.finishPlayback?.("stopped");
    const sequence = ++this.requestSerial;
    const result = new Promise<VoicePlaybackOutcome>((resolve) => {
      this.finishPlayback = resolve;
    });
    this.wantsPlay = true;
    this.currentId = target.messageId;
    this.status = "loading";
    this.durationMs = Math.max(0, target.durationMs);
    const position = fromBeginning ? 0 : Math.max(0, positionMs);
    this.positionMs = clamp(position, 0, this.durationMs || position);
    const needsNewSource =
      this.sourceId !== target.messageId || audio.error !== null;
    this.pendingSeekMs = null;
    this.seekTargetMs = null;
    if (needsNewSource) {
      this.sourceId = target.messageId;
      audio.pause();
      audio.src = voiceAudioUrl(target.audioId);
      audio.load();
      this.pendingSeekMs = this.positionMs > 0 ? this.positionMs : null;
    } else if (audio.readyState >= HTMLMediaElement.HAVE_METADATA) {
      this.beginSeek(audio, this.positionMs);
    } else {
      this.pendingSeekMs = this.positionMs > 0 ? this.positionMs : null;
    }
    this.notify();
    try {
      const attempt = audio.play();
      attempt.then(
        () => {
          if (
            sequence === this.requestSerial &&
            this.currentId === target.messageId &&
            this.wantsPlay &&
            this.status === "loading"
          )
            this.handlePlaying();
        },
        (error: unknown) => {
          if (sequence !== this.requestSerial) return;
          if (error instanceof DOMException && error.name === "AbortError")
            return;
          this.failPlayback(playbackFailure(error));
        },
      );
    } catch (error) {
      this.failPlayback(playbackFailure(error));
    }
    return result;
  }

  private pauseAndReset() {
    this.invalidateRequest();
    this.finishPlayback?.("stopped");
    this.finishPlayback = null;
    this.wantsPlay = false;
    this.pendingSeekMs = null;
    this.seekTargetMs = null;
    const audio = this.audio;
    audio?.pause();
    if (audio && audio.readyState >= HTMLMediaElement.HAVE_METADATA) {
      try {
        audio.currentTime = 0;
      } catch {
        // Nothing to rewind yet.
      }
    }
    if (this.currentId === null) return;
    this.currentId = null;
    this.status = "idle";
    this.positionMs = 0;
    this.stopTicker();
    this.notify();
  }

  private invalidateRequest() {
    this.requestSerial += 1;
    this.stopTicker();
  }

  private actualDurationMs() {
    const duration = this.audio?.duration;
    return typeof duration === "number" &&
      Number.isFinite(duration) &&
      duration > 0
      ? duration * 1000
      : this.durationMs;
  }

  private syncDuration = () => {
    if (!this.currentId) return;
    const audio = this.audio;
    if (!audio) return;
    const actual = this.actualDurationMs();
    if (actual > 0) this.durationMs = actual;
    if (
      this.pendingSeekMs !== null &&
      audio.readyState >= HTMLMediaElement.HAVE_METADATA
    ) {
      const pending = clamp(this.pendingSeekMs, 0, actual);
      this.pendingSeekMs = null;
      try {
        this.seekTargetMs =
          Math.abs(audio.currentTime * 1000 - pending) >= 1 ? pending : null;
        audio.currentTime = pending / 1000;
        this.positionMs = pending;
      } catch {
        this.seekTargetMs = null;
        this.pendingSeekMs = pending;
      }
    } else if (
      this.status === "paused" &&
      !audio.seeking &&
      this.seekTargetMs === null
    ) {
      this.positionMs = audio.currentTime * 1000;
    }
    this.notify();
  };

  private syncPosition = () => {
    const audio = this.audio;
    if (
      !audio ||
      !this.currentId ||
      this.pendingSeekMs !== null ||
      this.seekTargetMs !== null ||
      audio.seeking
    )
      return;
    const next = Math.round(audio.currentTime * 1000);
    if (next === this.positionMs) return;
    this.positionMs = next;
    this.notify();
  };

  private handleSeeked = () => {
    const audio = this.audio;
    if (!audio || !this.currentId || this.seekTargetMs === null) return;
    const actual = Math.round(audio.currentTime * 1000);
    if (audio.seeking || Math.abs(actual - this.seekTargetMs) > 1) return;
    this.seekTargetMs = null;
    this.positionMs = actual;
    this.notify();
  };

  private handlePlaying = () => {
    if (!this.currentId || !this.wantsPlay) return;
    this.status = "playing";
    this.notify();
    this.startTicker();
  };

  private handleWaiting = () => {
    if (!this.currentId || !this.wantsPlay || this.status !== "playing") return;
    this.status = "loading";
    this.stopTicker();
    this.notify();
  };

  private handleEnded = () => {
    if (!this.currentId || !this.wantsPlay) return;
    const audio = this.audio;
    this.invalidateRequest();
    this.wantsPlay = false;
    this.pendingSeekMs = null;
    this.seekTargetMs = null;
    this.currentId = null;
    this.status = "idle";
    this.positionMs = 0;
    if (audio) {
      try {
        audio.currentTime = 0;
      } catch {
        // The next play also starts at zero.
      }
    }
    this.notify();
    const resolve = this.finishPlayback;
    this.finishPlayback = null;
    resolve?.("ended");
  };

  private handleError = () => {
    if (!this.currentId || !this.wantsPlay) return;
    this.failPlayback("failed");
  };

  private failPlayback(kind: "blocked" | "failed") {
    if (!this.currentId) return;
    this.invalidateRequest();
    this.wantsPlay = false;
    this.pendingSeekMs = null;
    this.seekTargetMs = null;
    this.status = kind === "blocked" ? "blocked" : "error";
    this.notify();
    const resolve = this.finishPlayback;
    this.finishPlayback = null;
    resolve?.(kind);
  }

  private startTicker() {
    this.stopTicker();
    const tick = () => {
      this.frame = null;
      if (!this.currentId || !this.wantsPlay || this.status !== "playing")
        return;
      this.syncPosition();
      this.frame = window.requestAnimationFrame(tick);
    };
    this.frame = window.requestAnimationFrame(tick);
  }

  private stopTicker() {
    if (this.frame === null) return;
    window.cancelAnimationFrame(this.frame);
    this.frame = null;
  }
}

export function useVoicePlayback() {
  const controller = useRef<VoicePlayback | null>(null);
  if (!controller.current) controller.current = new VoicePlayback();
  useEffect(() => () => controller.current?.release(), []);
  return controller.current;
}

export function useVoicePlaybackState(
  playback: VoicePlayback,
  messageId: string,
  durationMs: number,
) {
  return useSyncExternalStore(playback.subscribe, () =>
    playback.getSnapshot(messageId, durationMs),
  );
}
