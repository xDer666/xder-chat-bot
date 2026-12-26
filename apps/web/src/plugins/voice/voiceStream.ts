// Browser WebSocket client for the voice plugin; query scope selects the character runtime.
import { apiPrefix } from "@xder/contracts";
import { characterQuery } from "../scope";

interface VoiceStreamCallbacks {
  onAudio: (samples: Float32Array, sampleRate: number) => void;
  onError: (message: string) => void;
  onUnexpectedClose: () => void;
}

function voiceStreamUrl() {
  const protocol = window.location.protocol === "https:" ? "wss:" : "ws:";
  return `${protocol}//${window.location.host}${apiPrefix}/voice/stream?${characterQuery()}`;
}

function decodePCM(buffer: ArrayBuffer) {
  const view = new DataView(buffer);
  const samples = new Float32Array(Math.floor(buffer.byteLength / 2));
  for (let index = 0; index < samples.length; index += 1)
    samples[index] = view.getInt16(index * 2, true) / 32768;
  return samples;
}

/** One browser-facing socket; Go keeps the matching Breeze session alive. */
export class VoiceStreamClient {
  private socket: WebSocket | null = null;
  private sampleRate = 24000;
  private opening: Promise<void> | null = null;
  private resolveOpening: (() => void) | null = null;
  private rejectOpening: ((error: Error) => void) | null = null;
  private finishTurn: (() => void) | null = null;
  private ready = false;
  private closing = false;

  constructor(private readonly callbacks: VoiceStreamCallbacks) {}

  get connected() {
    return this.ready && this.socket?.readyState === WebSocket.OPEN;
  }

  connect(instruction: string, seed: number): Promise<void> {
    if (this.connected) return Promise.resolve();
    if (this.opening) return this.opening;
    this.closing = false;
    this.ready = false;
    let socket: WebSocket;
    try {
      socket = new WebSocket(voiceStreamUrl());
    } catch {
      return Promise.reject(new Error("无法建立实时语音连接。"));
    }
    socket.binaryType = "arraybuffer";
    this.socket = socket;
    this.opening = new Promise<void>((resolve, reject) => {
      this.resolveOpening = resolve;
      this.rejectOpening = reject;
    });
    socket.onopen = () => {
      if (this.socket !== socket || this.closing) return;
      socket.send(JSON.stringify({ type: "start", instruction, seed }));
    };
    socket.onmessage = (event) => {
      if (this.socket !== socket) return;
      if (typeof event.data === "string") {
        this.handleControl(event.data);
        return;
      }
      if (event.data instanceof ArrayBuffer) {
        if (this.ready)
          this.callbacks.onAudio(decodePCM(event.data), this.sampleRate);
      }
    };
    socket.onerror = () => {
      if (this.socket !== socket) return;
      if (!this.ready) this.failOpening(new Error("实时语音连接失败。"));
    };
    socket.onclose = () => {
      if (this.socket !== socket) return;
      const wasReady = this.ready;
      this.ready = false;
      this.opening = null;
      this.socket = null;
      this.resolveTurn();
      if (!wasReady) this.failOpening(new Error("实时语音连接已关闭。"));
      if (!this.closing && wasReady) {
        this.callbacks.onUnexpectedClose();
      }
    };
    return this.opening;
  }

  private failOpening(error: Error) {
    const reject = this.rejectOpening;
    this.resolveOpening = null;
    this.rejectOpening = null;
    reject?.(error);
  }

  private handleControl(raw: string) {
    let message: { type?: string; sample_rate?: number; message?: string };
    try {
      message = JSON.parse(raw) as typeof message;
    } catch {
      return;
    }
    if (message.type === "ready") {
      if (typeof message.sample_rate === "number" && message.sample_rate > 0)
        this.sampleRate = message.sample_rate;
      this.ready = true;
      this.opening = null;
      const resolve = this.resolveOpening;
      this.resolveOpening = null;
      this.rejectOpening = null;
      resolve?.();
      return;
    }
    if (message.type === "done" || message.type === "cancelled") {
      this.resolveTurn();
      return;
    }
    if (message.type === "error") {
      const error = new Error(message.message || "实时语音合成失败。");
      if (!this.ready) {
        this.failOpening(error);
        this.closing = true;
        this.closeSocket();
      } else {
        this.callbacks.onError(error.message);
      }
    }
  }

  private resolveTurn() {
    const resolve = this.finishTurn;
    this.finishTurn = null;
    resolve?.();
  }

  sendText(text: string) {
    if (!this.connected || !text) return;
    this.socket?.send(JSON.stringify({ type: "text", text }));
  }

  /** Updates the tone instruction for the next turn inside the same Breeze session. */
  setInstruction(instruction: string) {
    if (!this.connected || !instruction) return;
    this.socket?.send(JSON.stringify({ type: "instruction_set", instruction }));
  }

  endTurn(remainder = "") {
    if (!this.connected) return Promise.resolve();
    return new Promise<void>((resolve) => {
      this.finishTurn = resolve;
      this.socket?.send(JSON.stringify({ type: "end", text: remainder }));
    });
  }

  cancelTurn() {
    if (this.connected) {
      this.socket?.send(JSON.stringify({ type: "cancel" }));
    }
    this.resolveTurn();
  }

  close() {
    this.closing = true;
    this.ready = false;
    this.resolveTurn();
    this.failOpening(new Error("实时语音连接已关闭。"));
    this.closeSocket();
    this.opening = null;
  }

  private closeSocket() {
    const socket = this.socket;
    this.socket = null;
    try {
      socket?.close();
    } catch {
      // The socket may still be connecting.
    }
  }
}
