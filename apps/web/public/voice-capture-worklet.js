class VoiceCaptureProcessor extends AudioWorkletProcessor {
  process(inputs) {
    const channel = inputs[0] && inputs[0][0];
    if (channel && channel.length > 0) {
      const copy = new Float32Array(channel.length);
      copy.set(channel);
      // currentFrame 是本渲染量子在音频时钟上的绝对样本序号。主线程用它判断
      // 有没有丢帧：发现空洞时能在接缝处做淡入淡出，而不是留下一声咔哒。
      this.port.postMessage({ samples: copy, frame: currentFrame }, [
        copy.buffer,
      ]);
    }
    return true;
  }
}
registerProcessor("xder-voice-capture", VoiceCaptureProcessor);
