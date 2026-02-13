/**
 * audio-processor.js — AudioWorklet for PCM capture and playback.
 *
 * Capture path:  float32 input → int16 buffer (160 samples / 20 ms) → postMessage to main thread
 * Playback path: main thread postMessage (int16 ArrayBuffer) → queue → float32 output
 *
 * PCM format: 16-bit signed LE, 8 000 Hz, mono, 160 samples per frame (320 bytes).
 */

class PCMProcessor extends AudioWorkletProcessor {
  constructor() {
    super();

    // Capture ring-buffer: accumulate samples until we hit a full 20 ms frame.
    this.captureBuffer = new Int16Array(160);
    this.captureIndex = 0;

    // Playback FIFO: queued Int16Array frames received from the main thread.
    this.playbackQueue = [];
    this.playbackFrame = null;
    this.playbackIndex = 0;

    // Receive playback PCM from main thread.
    this.port.onmessage = (event) => {
      this.playbackQueue.push(new Int16Array(event.data));
    };
  }

  process(inputs, outputs) {
    const input = inputs[0];
    const output = outputs[0];

    // ── Capture: float32 → int16, buffer 160 samples, post to main ───
    if (input.length > 0 && input[0].length > 0) {
      const samples = input[0];
      for (let i = 0; i < samples.length; i++) {
        // Clamp and convert float32 [-1, 1] → int16 [-32768, 32767]
        this.captureBuffer[this.captureIndex++] =
          Math.max(-32768, Math.min(32767, samples[i] * 32768));

        if (this.captureIndex === 160) {
          // Send a copy so the buffer can be reused immediately.
          this.port.postMessage(this.captureBuffer.buffer.slice(0));
          this.captureIndex = 0;
        }
      }
    }

    // ── Playback: dequeue int16 frame → float32 output ───────────────
    if (output.length > 0 && output[0].length > 0) {
      const outChannel = output[0];
      for (let i = 0; i < outChannel.length; i++) {
        if (!this.playbackFrame || this.playbackIndex >= this.playbackFrame.length) {
          this.playbackFrame = this.playbackQueue.length > 0 ? this.playbackQueue.shift() : null;
          this.playbackIndex = 0;
        }
        if (!this.playbackFrame) {
          outChannel[i] = 0;
          continue;
        }
        outChannel[i] = this.playbackFrame[this.playbackIndex++] / 32768;
      }
      // If queue is empty the output stays silent (zero-filled by default).
    }

    return true; // Keep processor alive.
  }
}

registerProcessor('pcm-processor', PCMProcessor);
