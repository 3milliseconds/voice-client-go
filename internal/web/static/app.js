/**
 * app.js — Voice Client main application.
 *
 * Manages WebSocket signaling (JSON text frames) and audio transport
 * (binary PCM frames) to the Go backend.  Uses AudioWorklet for
 * low-latency mic capture and speaker playback at 8 kHz / 16-bit / mono.
 */

(() => {
  'use strict';

  // ── State ──────────────────────────────────────────────────────────
  const state = {
    sessionId: localStorage.getItem('sessionId') || crypto.randomUUID(),
    ws: null,
    audioContext: null,
    audioWorklet: null,
    micStream: null,
    connected: false,
    callState: 'idle', // idle | ringing | connected | ended
    muted: false,
    micLevel: 0,
    rxLevel: 0,
    meterTimer: null,
  };

  // Persist session ID across reloads.
  localStorage.setItem('sessionId', state.sessionId);

  // ── DOM References ─────────────────────────────────────────────────
  const $ = (id) => document.getElementById(id);

  const els = {
    sessionBadge: $('session-badge'),
    configSection: $('config-section'),
    callSection: $('call-section'),

    // Config
    serverIp: $('server-ip'),
    serverPort: $('server-port'),
    transport: $('transport'),
    localIp: $('local-ip'),
    fromNumber: $('from-number'),
    useMtls: $('use-mtls'),
    caCert: $('ca-cert'),
    clientCert: $('client-cert'),
    clientKey: $('client-key'),
    srtpMode: $('srtp-mode'),
    connectBtn: $('connect-btn'),
    tlsSettings: $('tls-settings'),
    mtlsFields: $('mtls-fields'),

    // Call
    statusDot: $('status-dot'),
    statusLabel: $('status-label'),
    statusReason: $('status-reason'),
    dialNumber: $('dial-number'),
    callBtn: $('call-btn'),
    hangupBtn: $('hangup-btn'),
    muteBtn: $('mute-btn'),
    dtmfKeypad: $('dtmf-keypad'),
    disconnectBtn: $('disconnect-btn'),
    meterMic: $('meter-mic'),
    meterRx: $('meter-rx'),

    // Error
    errorToast: $('error-toast'),
    errorMessage: $('error-message'),
    errorDismiss: $('error-dismiss'),
  };

  // ── Helpers ────────────────────────────────────────────────────────

  function getDefaultLocalIP() {
    if (location.hostname === 'localhost' || location.hostname === '127.0.0.1') {
      return '127.0.0.1';
    }
    return '127.0.0.1';
  }

  function showError(msg) {
    els.errorMessage.textContent = msg;
    els.errorToast.classList.add('visible');
  }

  function hideError() {
    els.errorToast.classList.remove('visible');
  }

  function clamp01(value) {
    return Math.max(0, Math.min(1, value));
  }

  function pcmLevel(arrayBuffer) {
    const pcm = new Int16Array(arrayBuffer);
    if (pcm.length === 0) return 0;
    let sumSq = 0;
    for (let i = 0; i < pcm.length; i++) {
      const s = pcm[i] / 32768;
      sumSq += s * s;
    }
    return clamp01(Math.sqrt(sumSq / pcm.length));
  }

  function renderLevels() {
    if (els.meterMic) els.meterMic.style.width = `${Math.round(clamp01(state.micLevel) * 100)}%`;
    if (els.meterRx) els.meterRx.style.width = `${Math.round(clamp01(state.rxLevel) * 100)}%`;
  }

  function startLevelMeter() {
    if (state.meterTimer) return;
    state.meterTimer = setInterval(() => {
      state.micLevel *= 0.82;
      state.rxLevel *= 0.82;
      renderLevels();
    }, 80);
  }

  function stopLevelMeter() {
    if (state.meterTimer) {
      clearInterval(state.meterTimer);
      state.meterTimer = null;
    }
    state.micLevel = 0;
    state.rxLevel = 0;
    renderLevels();
  }

  // ── Config Persistence (localStorage) ───────────────────────────────

  const CONFIG_STORAGE_KEY = 'vc_config';

  /** IDs of all form fields we want to persist. */
  const PERSISTED_FIELDS = [
    'server-ip', 'server-port', 'transport', 'local-ip', 'from-number',
    'use-mtls', 'srtp-mode',
  ];
  const DIAL_STORAGE_KEY = 'vc_dial_number';
  const SENSITIVE_FIELDS = ['ca-cert', 'client-cert', 'client-key'];

  function saveConfigToStorage() {
    const data = {};
    for (const id of PERSISTED_FIELDS) {
      const el = document.getElementById(id);
      if (!el) continue;
      data[id] = el.type === 'checkbox' ? el.checked : el.value;
    }
    try { localStorage.setItem(CONFIG_STORAGE_KEY, JSON.stringify(data)); } catch (_) { /* quota */ }
  }

  function restoreConfigFromStorage() {
    let data;
    try { data = JSON.parse(localStorage.getItem(CONFIG_STORAGE_KEY)); } catch (_) { return; }
    if (!data) return;
    let scrubbed = false;
    for (const id of SENSITIVE_FIELDS) {
      if (Object.prototype.hasOwnProperty.call(data, id)) {
        delete data[id];
        scrubbed = true;
      }
    }
    if (scrubbed) {
      try { localStorage.setItem(CONFIG_STORAGE_KEY, JSON.stringify(data)); } catch (_) { /* quota */ }
    }
    for (const id of PERSISTED_FIELDS) {
      if (!(id in data)) continue;
      const el = document.getElementById(id);
      if (!el) continue;
      if (el.type === 'checkbox') {
        el.checked = data[id];
      } else {
        el.value = data[id];
      }
    }
  }

  // ── Config Form ────────────────────────────────────────────────────

  function applyConfigDefaults() {
    // Restore saved values first, then fill any remaining blanks.
    restoreConfigFromStorage();
    els.transport.value ||= 'tls';
    els.serverIp.value ||= location.hostname || '127.0.0.1';
    els.serverPort.value ||= '5061';
    els.localIp.value ||= getDefaultLocalIP();
    els.srtpMode.value ||= 'mandatory';
    // Restore dial number independently.
    try {
      const saved = localStorage.getItem(DIAL_STORAGE_KEY);
      if (saved) els.dialNumber.value = saved;
    } catch (_) { /* ignore */ }
  }

  function getConfigFromForm() {
    const localIP = els.localIp.value || getDefaultLocalIP();
    const transport = els.transport.value || 'tls';

    return {
      sip: {
        server_ip: els.serverIp.value || location.hostname || '127.0.0.1',
        server_port: parseInt(els.serverPort.value || (transport === 'udp' ? '5060' : '5061'), 10),
        transport: transport,
        local_ip: localIP,
        from_number: els.fromNumber.value,
      },
      tls: {
        use_mtls: els.useMtls.checked,
        ca_cert_pem: els.caCert.value,
        client_cert_pem: els.clientCert.value,
        client_key_pem: els.clientKey.value,
      },
      media: {
        codecs: ['pcmu', 'pcma'],
        ptime_ms: 20,
        srtp_mode: els.srtpMode.value || 'mandatory',
        dtmf_payload_type: 101,
        local_ip: localIP,
      },
    };
  }

  // ── UI Update ──────────────────────────────────────────────────────

  function updateUI() {
    // Session badge
    const shortId = state.sessionId.slice(0, 8);
    els.sessionBadge.textContent = shortId;
    els.sessionBadge.classList.toggle('ws-connected', state.connected);

    // Section visibility
    els.configSection.hidden = state.connected;
    els.callSection.hidden = !state.connected;

    // Status bar
    els.statusDot.className = 'status-dot ' + state.callState;
    els.statusLabel.textContent = state.callState;

    // Button states
    const inCall = state.callState === 'ringing' || state.callState === 'connected';
    els.callBtn.disabled = inCall;
    els.hangupBtn.disabled = !inCall;
    els.muteBtn.classList.toggle('active', state.muted);
    els.muteBtn.textContent = state.muted ? 'Unmute' : 'Mute';

    // DTMF only while connected
    els.dtmfKeypad.querySelectorAll('.dtmf-btn').forEach((btn) => {
      btn.disabled = state.callState !== 'connected';
    });
  }

  // ── Transport Toggle Logic ─────────────────────────────────────────

  function syncTransportUI() {
    const isTLS = els.transport.value === 'tls';
    els.serverPort.value = isTLS ? '5061' : '5060';

    if (isTLS) {
      els.tlsSettings.classList.remove('collapsed');
    } else {
      els.tlsSettings.classList.add('collapsed');
    }
  }

  // ── WebSocket ──────────────────────────────────────────────────────

  function connect(config) {
    const proto = location.protocol === 'https:' ? 'wss' : 'ws';
    const wsUrl = `${proto}://${location.host}/ws`;
    state.ws = new WebSocket(wsUrl);
    state.ws.binaryType = 'arraybuffer';

    state.ws.onopen = () => {
      state.ws.send(JSON.stringify({
        type: 'connect',
        session_id: state.sessionId,
        config: config,
      }));
    };

    state.ws.onmessage = (event) => {
      if (event.data instanceof ArrayBuffer) {
        handleAudioData(event.data);
      } else {
        handleSignaling(JSON.parse(event.data));
      }
    };

    state.ws.onerror = () => {
      showError('WebSocket connection error');
    };

    state.ws.onclose = (event) => {
      const wasConnected = state.connected;
      state.connected = false;
      state.callState = 'idle';
      state.muted = false;
      teardownAudio();
      updateUI();
      if (!wasConnected && event.code !== 1000) {
        showError(event.reason || 'Connection closed before setup completed');
      }
    };
  }

  function disconnect() {
    if (state.ws) {
      state.ws.close();
      state.ws = null;
    }
  }

  // ── Signaling Handlers ─────────────────────────────────────────────

  function handleSignaling(msg) {
    switch (msg.type) {
      case 'connected':
        if (msg.session_id && msg.session_id !== state.sessionId) {
          showError('session_id mismatch from server');
          state.ws.close();
          return;
        }
        state.connected = true;
        initAudio();
        updateUI();
        break;

      case 'state':
        state.callState = msg.state; // ringing | connected | ended
        if (msg.reason) {
          els.statusReason.textContent = msg.reason;
        } else {
          els.statusReason.textContent = '';
        }
        updateUI();
        break;

      case 'error':
        showError(msg.message || 'Unknown server error');
        break;
    }
  }

  function sendCall(number) {
    if (state.ws && state.connected) {
      state.ws.send(JSON.stringify({ type: 'call', number }));
    }
  }

  function sendHangup() {
    if (state.ws && state.connected) {
      state.ws.send(JSON.stringify({ type: 'hangup' }));
    }
  }

  function sendDTMF(digit) {
    if (state.ws && state.connected) {
      state.ws.send(JSON.stringify({ type: 'dtmf', digit }));
    }
  }

  function sendMute(enabled) {
    state.muted = enabled;
    if (state.ws && state.connected) {
      state.ws.send(JSON.stringify({ type: 'mute', enabled }));
    }
    updateUI();
  }

  // ── Audio Pipeline ─────────────────────────────────────────────────

  async function initAudio() {
    try {
      // Request microphone access.
      state.micStream = await navigator.mediaDevices.getUserMedia({
        audio: {
          sampleRate: 8000,
          channelCount: 1,
          echoCancellation: true,
          noiseSuppression: true,
        },
      });

      // Create AudioContext at 8 kHz.
      state.audioContext = new AudioContext({ sampleRate: 8000 });

      // Load the AudioWorklet module.
      await state.audioContext.audioWorklet.addModule('audio-processor.js');

      // Instantiate the worklet node.
      state.audioWorklet = new AudioWorkletNode(state.audioContext, 'pcm-processor');

      // Connect mic source → worklet → destination (for playback output).
      const source = state.audioContext.createMediaStreamSource(state.micStream);
      source.connect(state.audioWorklet);
      state.audioWorklet.connect(state.audioContext.destination);

      // Worklet posts captured PCM frames to main thread → WebSocket.
      state.audioWorklet.port.onmessage = (event) => {
        state.micLevel = Math.max(state.micLevel * 0.7, pcmLevel(event.data));
        renderLevels();
        if (!state.muted && state.callState === 'connected' && state.ws) {
          state.ws.send(event.data); // ArrayBuffer, 320 bytes
        }
      };
      startLevelMeter();
    } catch (err) {
      showError('Microphone access denied or audio init failed: ' + err.message);
    }
  }

  function handleAudioData(arrayBuffer) {
    state.rxLevel = Math.max(state.rxLevel * 0.7, pcmLevel(arrayBuffer));
    renderLevels();
    if (state.audioWorklet) {
      state.audioWorklet.port.postMessage(arrayBuffer);
    }
  }

  function teardownAudio() {
    if (state.audioWorklet) {
      state.audioWorklet.disconnect();
      state.audioWorklet = null;
    }
    if (state.micStream) {
      state.micStream.getTracks().forEach((t) => t.stop());
      state.micStream = null;
    }
    if (state.audioContext) {
      state.audioContext.close().catch(() => { });
      state.audioContext = null;
    }
    stopLevelMeter();
  }

  // ── Event Bindings ─────────────────────────────────────────────────

  document.addEventListener('DOMContentLoaded', () => {
    applyConfigDefaults();
    syncTransportUI();
    updateUI();
    renderLevels();

    // Transport change → update port & TLS visibility.
    els.transport.addEventListener('change', syncTransportUI);

    // Connect button.
    els.connectBtn.addEventListener('click', () => {
      hideError();
      const config = getConfigFromForm();
      saveConfigToStorage();
      connect(config);
    });

    // Disconnect button.
    els.disconnectBtn.addEventListener('click', () => {
      disconnect();
    });

    // Call button.
    els.callBtn.addEventListener('click', () => {
      const number = els.dialNumber.value.trim();
      if (!number) {
        showError('Enter a phone number');
        return;
      }
      hideError();
      try { localStorage.setItem(DIAL_STORAGE_KEY, number); } catch (_) { /* quota */ }
      sendCall(number);
    });

    // Hangup button.
    els.hangupBtn.addEventListener('click', () => {
      sendHangup();
    });

    // Mute toggle.
    els.muteBtn.addEventListener('click', () => {
      sendMute(!state.muted);
    });

    // DTMF keypad.
    els.dtmfKeypad.addEventListener('click', (e) => {
      const btn = e.target.closest('.dtmf-btn');
      if (btn && !btn.disabled) {
        const digit = btn.dataset.digit;
        sendDTMF(digit);
      }
    });

    // Error dismiss.
    els.errorDismiss.addEventListener('click', hideError);

    // File inputs: read selected file and populate the matching textarea.
    document.querySelectorAll('input[type="file"][data-target]').forEach((fileInput) => {
      fileInput.addEventListener('change', (e) => {
        const file = e.target.files[0];
        if (!file) return;
        const targetId = fileInput.dataset.target;
        const textarea = document.getElementById(targetId);
        if (!textarea) return;
        const reader = new FileReader();
        reader.onload = () => { textarea.value = reader.result; };
        reader.onerror = () => { showError('Failed to read file: ' + file.name); };
        reader.readAsText(file);
        // Reset so the same file can be re-selected.
        e.target.value = '';
      });
    });
  });
})();
