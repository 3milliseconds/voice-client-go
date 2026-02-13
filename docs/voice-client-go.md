# Voice Client Spec and Implementation Plan (Go + Browser)
Date: 2026-02-12
Status: Draft

**Summary**
This is a web-based SIP client. A Go backend handles SIP signaling and RTP/SRTP media, while a browser frontend handles audio input/output via Web Audio APIs. The browser connects to the Go backend via a single WebSocket connection for both signaling (JSON) and audio transport (binary PCM frames). All configuration (including mTLS certificates) is passed from the browser at connection time. Multiple users are supported via UUID-based sessions. All state is in-memory (no persistence).

**Goal**
- Connect to the remote SIP server and exchange two-way voice audio.
- Use browser for audio capture (microphone) and playback (speakers).
- Support multiple concurrent users (identified by UUID).
- Support both secure (TLS/mTLS + SRTP) and insecure (UDP + RTP) modes.

**Non-goals**
- Video calls.
- Advanced telephony features (transfer, conferencing, recording).
- Any SIP server responsibilities (proxy, registrar, gateway).
- Persistent storage (database, files).
- User authentication (users self-identify with UUID).

**Stack and Libraries**
- Language: Go (backend), JavaScript (frontend)
- SIP/SDP: `github.com/emiago/sipgo` (pure Go SIP stack, RFC 3261/3581/6026)
- SRTP: `github.com/pion/srtp/v3` (for SIP-side SRTP)
- RTP: `github.com/pion/rtp` (RTP packet handling)
- HTTP Server: `net/http` (stdlib)
- WebSocket: `github.com/coder/websocket` (formerly nhooyr.io/websocket)
- Static Embedding: `embed` (stdlib, Go 1.16+)
- Logging: `log/slog` (stdlib structured logging)
- Frontend: Vanilla JS with Web Audio API (`getUserMedia`, `AudioWorklet`)

**Target Platform**
- Any modern browser (Chrome, Firefox, Safari, Edge)
- Go backend runs on any OS (macOS, Linux, Windows)

**Protocol Requirements**
- SIP over TLS (SIPS) using TCP 5061 when conforming to the server requirements.
- Direct INVITE to server IP.
- SDP for media negotiation.
- SRTP required, SDES keying only when conforming to the server requirements.
- Codecs: G.711u (PCMU) and G.711a (PCMA).
- ptime = 20 ms.
- ss = 0.
- DTMF: RFC2833 out-of-band payload type 101.
- Re-INVITE session timers = 1800 seconds.
- Dialing: E.164 with CC + 10-digit DNIS for inbound and outbound calls.

**Security Requirements (Conformant Profile)**
- mTLS for SIP signaling.
- TLS version 1.2 only.
- Public CA-signed certificates only (DigiCert).
- SRTP required for media.
- Certs and keys stored locally with OS file permissions.
- No plaintext secrets in logs.

**Optional Non-conformant Mode (Config Flags)**
For local testing only, the client can disable mTLS, TCP/TLS, and SRTP:
- `sip.transport = "udp"` (SIP over UDP, typically port 5060)
- `sip.use_mtls = false`
- `media.srtp_mode = "disabled"` (RTP over UDP)
This mode does not conform to the server requirements.

**Server Requirements**
- SIP signaling and media must use public IPs.
- SIP signaling port is TCP 5061.
- SRTP enabled for media.
- DTMF payload type 101, out-of-band.
- Re-INVITE timers set to 1800 seconds.
- Dialing uses E.164 with CC + 10-digit DNIS.
- Pseudo/virtual numbers may be provided by the server.
- Area codes 555, 999, and 700 are reserved for pseudo numbers.
- Pseudo numbers route only over SIP trunk.

**TLS Cipher Suites**
- RSA-with-AES-256-CBC-SHA-256
- RSA-with-AES-128-CBC-SHA-256
- RSA-with-AES-128-CBC-SHA
- TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256
- TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384

**SRTP Crypto Suites (SDES a=crypto)**
- AES_CM_128_HMAC_SHA1_80
- AES_CM_128_HMAC_SHA1_32

**Server Configuration**
The server only needs minimal startup configuration (listen address). All SIP/media configuration is passed per-session from the browser via WebSocket.

Server CLI:
- `--addr <host:port>` (listen address, default: `:2222`)
- `--static <path>` (optional: serve static files from directory instead of embedded)

Example:
```bash
# Run with embedded static files
./voice-client --addr :2222

# Run with external static files (for frontend development)
./voice-client --addr :2222 --static ./web
```

**Session Configuration (from Browser)**
All configuration is passed from the browser when initiating a session via WebSocket `connect` message. This includes:
- SIP server details (IP, port, transport)
- mTLS certificates (CA cert, client cert, client key as PEM strings)
- Media settings (codecs, SRTP mode)
- User identification (UUID)

Port defaults:
- UDP: 5060
- TCP/TLS: 5061

**Certificate Passing**
- Certificates are passed as PEM-encoded strings in the WebSocket `connect` message.
- Go parses them at runtime using `tls.X509KeyPair()` and `x509.NewCertPool()`.
- Certificates are held in-memory for the session duration only.
- No certificates are stored on disk by the server.

**WebSocket Protocol**
Single WebSocket connection handles both signaling (JSON) and audio (binary).
Each user is identified by a UUID (generated client-side, passed in `connect` message).

**Text Messages (JSON) - Signaling:**
```json
// Browser -> Server: Connect and configure session (MUST be first message)
{
  "type": "connect",
  "session_id": "550e8400-e29b-41d4-a716-446655440000",
  "config": {
    "sip": {
      "server_ip": "208.69.29.54",
      "server_port": 5061,
      "transport": "tls",
      "local_ip": "128.6.3.10",
      "from_number": "+15512041686"
    },
    "tls": {
      "use_mtls": true,
      "ca_cert_pem": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----",
      "client_cert_pem": "-----BEGIN CERTIFICATE-----\n...\n-----END CERTIFICATE-----",
      "client_key_pem": "-----BEGIN PRIVATE KEY-----\n...\n-----END PRIVATE KEY-----"
    },
    "media": {
      "codecs": ["pcmu", "pcma"],
      "ptime_ms": 20,
      "srtp_mode": "mandatory",
      "dtmf_payload_type": 101,
      "local_ip": "128.6.3.10"
    }
  }
}

// Browser -> Server: Connect with UDP/RTP (insecure mode)
{
  "type": "connect",
  "session_id": "550e8400-e29b-41d4-a716-446655440000",
  "config": {
    "sip": {
      "server_ip": "192.168.1.100",
      "server_port": 5060,
      "transport": "udp",
      "local_ip": "192.168.1.50",
      "from_number": "+15551234567"
    },
    "media": {
      "codecs": ["pcmu"],
      "ptime_ms": 20,
      "srtp_mode": "disabled",
      "dtmf_payload_type": 101,
      "local_ip": "192.168.1.50"
    }
  }
}

// Server -> Browser: Connection acknowledged
{"type": "connected", "session_id": "550e8400-e29b-41d4-a716-446655440000"}

// Browser -> Server: Initiate call
{"type": "call", "number": "+18005551234"}

// Browser -> Server: Hangup
{"type": "hangup"}

// Browser -> Server: DTMF digit
{"type": "dtmf", "digit": "5"}

// Browser -> Server: Mute toggle
{"type": "mute", "enabled": true}

// Server -> Browser: Call state update
{"type": "state", "state": "ringing|connected|ended", "reason": "..."}

// Server -> Browser: Error
{"type": "error", "message": "..."}
```

**Binary Messages - Audio:**
```
Browser -> Server: PCM audio frame (microphone)
Server -> Browser: PCM audio frame (speaker)

Format: 16-bit signed integer, little-endian, 8000 Hz, mono
Frame size: 160 samples × 2 bytes = 320 bytes (20ms of audio)
```

**Multi-User Session Management**
- Each WebSocket connection = one user session
- User identified by `session_id` (UUID) in `connect` message
- Server maintains in-memory map: `session_id -> Session`
- Session holds: SIP client, RTP/SRTP session, call state, config
- Session destroyed on WebSocket disconnect
- No persistence - all state lost on server restart

**Logging**
- Structured logs to stdout and a local file using `log/slog`.
- Redact private keys and secrets.

**Reference SIP INVITE Examples**
Inbound to server:
```text
INVITE sip:+18482676500@208.69.29.54:5061 SIP/2.0
Via: SIP/2.0/TLS 128.6.3.10:5061;branch=z9hG4bKA2C4DA347
From: <sip:+15512041686@128.6.3.10>;tag=36273D9B-1458
To: <sip:+18482676500@208.69.29.54>
Date: Sun, 01 Sep 2024 15:18:07 GMT
Call-ID: 39DE9760-67AC11EF-843BF2B5-3EA47428@128.6.3.10
Supported: 100rel,timer,resource-priority,replaces,sdp-anat
Min-SE: 1800
User-Agent: voice-client-go/1.0
Allow: INVITE, OPTIONS, BYE, CANCEL, ACK, PRACK, REFER, SUBSCRIBE, NOTIFY, INFO, REGISTER
CSeq: 101 INVITE
Timestamp: 1725203887
Contact: <sip:+15512041686@128.6.3.10:5061;transport=tls>
```

Outbound from server:
```text
INVITE sip:+18482679986@128.6.3.10:5061 SIP/2.0
Via: SIP/2.0/TLS 162.213.153.52:5061;branch=z9hG4bK04B33c55681c6e1b572
From: "+18484454357" <sip:+18484454357@162.213.153.52>;tag=gK0418dc31
To: <sip:+18482679986@128.6.3.10>
Call-ID: 174384969_128947347@162.213.153.52
CSeq: 285288 INVITE
Max-Forwards: 70
Allow: INVITE,ACK,CANCEL,BYE,REGISTER,INFO,SUBSCRIBE,NOTIFY,PRACK,UPDATE,OPTIONS,MESSAGE,PUBLISH
Accept: application/sdp, application/isup, application/dtmf, application/dtmf-relay, multipart/mixed
Contact: "+18484454357" <sip:+18484454357@162.213.153.52:5061;transport=tls>
P-Asserted-Identity: "+18484454357" <sip:+18484454357@162.213.153.52:5061>
Allow-Events: talk, hold, conference, presence, as-feature-event, dialog, line-seize, call-info, sla,
```

**Project Structure**
```
voice-client-go/
├── cmd/
│   └── server/
│       └── main.go           # HTTP/WebSocket server entry point
├── internal/
│   ├── session/
│   │   └── session.go        # User session management (in-memory)
│   ├── sip/
│   │   ├── client.go         # SIP client (sipgo wrapper)
│   │   ├── dialog.go         # Dialog/call state management
│   │   └── sdp.go            # SDP generation/parsing
│   ├── media/
│   │   ├── rtp.go            # RTP session handling
│   │   ├── srtp.go           # SRTP encryption (pion/srtp)
│   │   ├── codec.go          # G.711 PCMU/PCMA encoding
│   │   └── dtmf.go           # RFC2833 DTMF handling
│   └── web/
│       ├── handler.go        # HTTP handlers (embedded static files)
│       ├── websocket.go      # WebSocket handler (signaling + audio)
│       ├── embed.go          # //go:embed static/*
│       └── static/           # Frontend files (embedded into binary)
│           ├── index.html    # Main UI
│           ├── app.js        # WebSocket + AudioWorklet client
│           ├── audio-processor.js  # AudioWorklet for PCM capture/playback
│           └── style.css     # Styling
├── go.mod
└── go.sum
```

**Static File Embedding**
The `internal/web/static/` directory is embedded into the Go binary:
```go
// internal/web/embed.go
package web

import "embed"

//go:embed static/*
var StaticFiles embed.FS
```

This allows:
1. Single binary deployment (no external files needed)
2. Optional `--static` flag to serve from filesystem (for frontend development)
3. Frontend can be copied out and served separately if needed

**Implementation Plan**
1. Initialize Go module and add dependencies (`sipgo`, `pion/srtp`, `pion/rtp`, `websocket`).
2. Implement static file embedding with `//go:embed` and optional filesystem fallback.
3. Implement HTTP server to serve static files (embedded or from `--static` path).
4. Implement session manager (in-memory map of `session_id -> Session`).
5. Implement WebSocket endpoint with `connect` message parsing and session creation.
6. Implement TLS configuration with mTLS support (certs from PEM strings), enforcing TLS 1.2.
7. Implement UDP transport option for non-secure mode.
8. Build SIP client wrapper using `sipgo.NewUA()`, `sipgo.NewClient()`, `sipgo.NewServer()`.
9. Implement SDP generation for PCMU/PCMA codecs with ptime=20, SRTP crypto lines (when enabled).
10. Implement G.711 μ-law/A-law encoding/decoding (PCM ↔ G.711).
11. Implement RTP packetization with `pion/rtp` (20ms frames, sequence numbers, timestamps).
12. Implement SRTP context using `pion/srtp` with SDES keying from SDP (when enabled).
13. Implement RFC2833 DTMF out-of-band with payload type 101.
14. Build browser UI: config form, AudioWorklet for mic capture, WebSocket for transport.
15. Add structured logging with secret redaction.
16. Validate call flows and media in a local test environment.

**Browser Audio Pipeline**
- AudioWorklet runs in a separate thread for low-latency audio processing
- PCM format: 16-bit signed integer, 8000 Hz sample rate, mono
- Frame size: 160 samples = 20ms (matches SIP ptime)
- Binary WebSocket message: 320 bytes per frame (160 samples × 2 bytes)

**Browser UI Features**
- Configuration form:
  - SIP server IP and port (default port: 5060 for UDP, 5061 for TLS)
  - Transport toggle (UDP / TLS)
  - mTLS toggle (when TLS selected)
  - Certificate upload/paste (CA cert, client cert, client key)
  - SRTP toggle (mandatory / disabled)
  - From number (E.164)
  - Local IP
- Request microphone permission via `getUserMedia()`
- Display call status (idle, ringing, connected, ended)
- Call button with E.164 number input
- Hangup button
- Mute/unmute toggle
- DTMF keypad
- Volume indicator
- Session ID display (auto-generated UUID, stored in localStorage)

**Testing Plan**
- WebSocket connection establishment.
- Audio round-trip (browser mic → Go → browser speaker via loopback).
- TLS handshake with mTLS (SIP side).
- Call setup and teardown (INVITE/200/ACK/BYE).
- SRTP negotiation and media flow.
- PCM ↔ G.711 transcoding correctness.
- DTMF out-of-band PT 101.
- Negative tests: invalid cert, SRTP mismatch, unsupported codec.

**Dependencies**
```
go get github.com/emiago/sipgo
go get github.com/pion/srtp/v3
go get github.com/pion/rtp
go get github.com/coder/websocket
```

**Next Step**
Proceed to implementation.
