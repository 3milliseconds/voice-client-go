# Frontend Spec (Browser)

## Overview
Vanilla JavaScript application that captures microphone audio, sends/receives PCM over WebSocket, and provides UI for SIP call control.

## Files

```
internal/web/static/
├── index.html          # Main HTML structure
├── app.js              # Main application logic
├── audio-processor.js  # AudioWorklet for PCM processing
└── style.css           # Styling
```

No bundler required. Files loaded directly by browser.

## index.html

```html
<!DOCTYPE html>
<html>
<head>
  <meta charset="UTF-8">
  <meta name="viewport" content="width=device-width, initial-scale=1.0">
  <title>Voice Client</title>
  <link rel="stylesheet" href="style.css">
</head>
<body>
  <div id="app">
    <!-- Config Section -->
    <section id="config-section">
      <h2>Configuration</h2>
      <!-- SIP Settings -->
      <!-- TLS Settings -->
      <!-- Media Settings -->
      <button id="connect-btn">Connect</button>
    </section>

    <!-- Call Section (hidden until connected) -->
    <section id="call-section" hidden>
      <div id="status">Idle</div>
      <input id="dial-number" type="tel" placeholder="+1234567890">
      <button id="call-btn">Call</button>
      <button id="hangup-btn" disabled>Hangup</button>
      <button id="mute-btn">Mute</button>
      <!-- DTMF Keypad -->
      <div id="dtmf-keypad">...</div>
    </section>
  </div>
  <script src="app.js"></script>
</body>
</html>
```

## app.js

### State
```javascript
const state = {
  sessionId: localStorage.getItem('sessionId') || crypto.randomUUID(),
  ws: null,
  audioContext: null,
  audioWorklet: null,
  micStream: null,
  connected: false,
  callState: 'idle',  // idle, ringing, connected, ended
  muted: false
};

// Persist sessionId
localStorage.setItem('sessionId', state.sessionId);
```

### WebSocket Connection
```javascript
function connect(config) {
  const wsUrl = `ws://${location.host}/ws`;
  state.ws = new WebSocket(wsUrl);
  state.ws.binaryType = 'arraybuffer';

  state.ws.onopen = () => {
    // Send connect message with config
    state.ws.send(JSON.stringify({
      type: 'connect',
      session_id: state.sessionId,
      config: config
    }));
  };

  state.ws.onmessage = (event) => {
    if (event.data instanceof ArrayBuffer) {
      // Binary: PCM audio for playback
      handleAudioData(event.data);
    } else {
      // JSON: signaling
      handleSignaling(JSON.parse(event.data));
    }
  };

  state.ws.onclose = () => {
    state.connected = false;
    updateUI();
  };
}
```

### Signaling Handlers
```javascript
function handleSignaling(msg) {
  switch (msg.type) {
    case 'connected':
      // Optional sanity check: server should echo the same session_id
      if (msg.session_id && msg.session_id !== state.sessionId) {
        showError('session_id mismatch');
        state.ws.close();
        return;
      }
      state.connected = true;
      initAudio();
      updateUI();
      break;
    case 'state':
      state.callState = msg.state;
      updateUI();
      break;
    case 'error':
      showError(msg.message);
      break;
  }
}

function call(number) {
  state.ws.send(JSON.stringify({ type: 'call', number }));
}

function hangup() {
  state.ws.send(JSON.stringify({ type: 'hangup' }));
}

function sendDTMF(digit) {
  state.ws.send(JSON.stringify({ type: 'dtmf', digit }));
}

function setMute(enabled) {
  state.muted = enabled;
  state.ws.send(JSON.stringify({ type: 'mute', enabled }));
}
```

### Audio Initialization
```javascript
async function initAudio() {
  // Request microphone
  state.micStream = await navigator.mediaDevices.getUserMedia({
    audio: {
      sampleRate: 8000,
      channelCount: 1,
      echoCancellation: true,
      noiseSuppression: true
    }
  });

  // Create AudioContext at 8kHz
  state.audioContext = new AudioContext({ sampleRate: 8000 });

  // Load AudioWorklet
  await state.audioContext.audioWorklet.addModule('audio-processor.js');

  // Create worklet node
  state.audioWorklet = new AudioWorkletNode(state.audioContext, 'pcm-processor');

  // Connect microphone -> worklet
  const source = state.audioContext.createMediaStreamSource(state.micStream);
  source.connect(state.audioWorklet);

  // Worklet sends PCM to main thread
  state.audioWorklet.port.onmessage = (event) => {
    if (!state.muted && state.callState === 'connected') {
      state.ws.send(event.data);  // ArrayBuffer
    }
  };
}
```

### Audio Playback
```javascript
function handleAudioData(arrayBuffer) {
  if (state.audioWorklet) {
    state.audioWorklet.port.postMessage(arrayBuffer);
  }
}
```

### Config Form
```javascript
function getDefaultLocalIP() {
  // Local development default: localhost loopback.
  if (location.hostname === 'localhost' || location.hostname === '127.0.0.1') {
    return '127.0.0.1';
  }
  return '127.0.0.1';
}

function applyConfigDefaults() {
  document.getElementById('transport').value ||= 'tls';
  document.getElementById('server-ip').value ||= location.hostname || '127.0.0.1';
  document.getElementById('server-port').value ||= '5061';
  document.getElementById('local-ip').value ||= getDefaultLocalIP();
  document.getElementById('srtp-mode').value ||= 'mandatory';
}

document.addEventListener('DOMContentLoaded', () => {
  applyConfigDefaults();
  document.getElementById('transport').addEventListener('change', (e) => {
    const portEl = document.getElementById('server-port');
    portEl.value = e.target.value === 'udp' ? '5060' : '5061';
  });
});

function getConfigFromForm() {
  const localIP = document.getElementById('local-ip').value || getDefaultLocalIP();
  const transport = document.getElementById('transport').value || 'tls';
  return {
    sip: {
      server_ip: document.getElementById('server-ip').value || location.hostname || '127.0.0.1',
      server_port: parseInt(document.getElementById('server-port').value || (transport === 'udp' ? '5060' : '5061'), 10),
      transport: transport,
      local_ip: localIP,
      from_number: document.getElementById('from-number').value
    },
    tls: {
      use_mtls: document.getElementById('use-mtls').checked,
      ca_cert_pem: document.getElementById('ca-cert').value,
      client_cert_pem: document.getElementById('client-cert').value,
      client_key_pem: document.getElementById('client-key').value
    },
    media: {
      codecs: ['pcmu', 'pcma'],
      ptime_ms: 20,
      srtp_mode: document.getElementById('srtp-mode').value || 'mandatory',
      dtmf_payload_type: 101,
      local_ip: localIP
    }
  };
}
```

### Default Form Values
- `transport`: `tls`
- `server_ip`: current page hostname (fallback `127.0.0.1`)
- `server_port`: `5061` for TLS, `5060` for UDP
- `local_ip`: `127.0.0.1` (localhost/loopback default for local development)
- `srtp_mode`: `mandatory`
- `media.codecs`: `["pcmu", "pcma"]`
- `media.ptime_ms`: `20`
- `media.dtmf_payload_type`: `101`

## audio-processor.js (AudioWorklet)

```javascript
class PCMProcessor extends AudioWorkletProcessor {
  constructor() {
    super();
    this.buffer = new Int16Array(160);  // 20ms at 8kHz
    this.bufferIndex = 0;

    // Receive playback audio from main thread
    this.playbackQueue = [];
    this.port.onmessage = (event) => {
      this.playbackQueue.push(new Int16Array(event.data));
    };
  }

  process(inputs, outputs) {
    const input = inputs[0];
    const output = outputs[0];

    // Capture: float32 -> int16, buffer 160 samples, send to main thread
    if (input.length > 0 && input[0].length > 0) {
      const samples = input[0];
      for (let i = 0; i < samples.length; i++) {
        this.buffer[this.bufferIndex++] = Math.max(-32768, Math.min(32767, samples[i] * 32768));
        if (this.bufferIndex === 160) {
          this.port.postMessage(this.buffer.buffer.slice(0));
          this.bufferIndex = 0;
        }
      }
    }

    // Playback: int16 -> float32
    if (output.length > 0 && output[0].length > 0) {
      const outSamples = output[0];
      if (this.playbackQueue.length > 0) {
        const pcm = this.playbackQueue.shift();
        for (let i = 0; i < outSamples.length && i < pcm.length; i++) {
          outSamples[i] = pcm[i] / 32768;
        }
      }
    }

    return true;  // Keep processor alive
  }
}

registerProcessor('pcm-processor', PCMProcessor);
```
