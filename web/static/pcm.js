// runs next to the microphone and hands the samples to the page
registerProcessor('pcm', class extends AudioWorkletProcessor {
  constructor() { super(); this.buf = new Float32Array(2048); this.n = 0; }
  process(inputs) {
    const ch = inputs[0]; if (!ch || !ch.length) return true;
    for (let i = 0; i < ch[0].length; i++) {
      let v = 0; for (const c of ch) v += c[i];
      this.buf[this.n++] = v / ch.length;
      if (this.n === this.buf.length) { this.port.postMessage(this.buf.slice()); this.n = 0; }
    }
    return true;
  }
});
