# Backend Spec (Go Server)

## Overview
Go backend for a browser-based SIP client. The backend owns SIP signaling and RTP/SRTP media. The browser connects over one WebSocket for both signaling (JSON text frames) and audio transport (binary PCM frames).

## Responsibilities
- Serve frontend assets (embedded by default, filesystem override for development).
- Accept WebSocket sessions at `/ws`.
- Create and manage one in-memory voice session per connected browser client (`session_id` UUID).
- Bridge browser PCM audio <-> SIP RTP/SRTP media.
- Execute SIP call control (`INVITE`, `ACK`, `BYE`, DTMF).
- Enforce conformant security profile (TLS/mTLS + SRTP) with optional insecure test mode.

## Runtime and CLI

```bash
./voice-client --addr :2222
./voice-client --addr :2222 --static ./web
```

- `--addr <host:port>`: HTTP/WebSocket listen address (default `:2222`)
- `--static <path>`: serve static files from disk; if unset, serve embedded files

## Dependencies
- `github.com/emiago/sipgo` (SIP/SDP over UDP/TLS)
- `github.com/pion/rtp` (RTP packet handling)
- `github.com/pion/srtp/v3` (SRTP encrypt/decrypt)
- `github.com/coder/websocket` (WebSocket transport)
- Go stdlib: `net/http`, `embed`, `crypto/tls`, `crypto/x509`, `log/slog`

## Package Layout

```text
cmd/server/main.go
internal/web/{handler.go,websocket.go,embed.go,static/*}
internal/session/session.go
internal/sip/{client.go,dialog.go,sdp.go}
internal/media/{pipeline.go,rtp.go,srtp.go,codec.go,dtmf.go}
```

## Server Endpoints
- `GET /`: frontend entrypoint
- `GET /ws`: WebSocket endpoint (text + binary frames over one connection)

## Session Model

```go
type Session struct {
    SessionID string
    Config    SessionConfig
    Browser   BrowserEndpoint
    SIP       SIPState
    Media     MediaState
    Pipelines SessionPipelines
    CallState CallState
    Muted     bool
}

type SessionPipelines struct {
    Lifecycle media.Lifecycle
    Uplink    *media.UplinkPipeline
    Downlink  *media.DownlinkPipeline
    SignalOut chan []byte
}

type SessionManager struct {
    mu              sync.RWMutex
    sessions        map[string]*Session // session_id -> session
    callIDToSession map[string]string   // SIP Call-ID -> session_id
}
```

- Each WebSocket connection maps to one user session.
- `session_id` is client-provided UUID and must be unique among active sessions.
- All state is in memory; server restart drops all sessions.
- On WebSocket close, session teardown must close SIP/media resources and remove map entry.

### Session Data Stored Per `session_id`
- Frontend session config (`sip`, `tls`, `media`) from first `connect` message.
- Browser endpoint metadata:
  - `remote_addr` (IP/port from WebSocket peer)
  - active WebSocket connection pointer
- SIP state:
  - SIP client/UA handle
  - active dialog handle
  - SIP `Call-ID`
- RTP endpoint tuple state:
  - client/local RTP endpoint (`local_ip`, local RTP port allocated by Go backend)
  - remote RTP endpoint from SDP answer/offer (IP + RTP port from SIP peer)
- Media conversion state:
  - encoder and decoder instances (PCM16 <-> G.711)
  - RTP packetizer/depacketizer state (sequence and timestamp)
- Lifecycle control:
  - per-session context/cancel func
  - worker wait group
  - separate media pipelines:
    - `Uplink` (browser -> backend -> RTP): `BrowserPCMIn`, `OutboundRTP`
    - `Downlink` (RTP -> backend -> browser): `InboundRTP`, `BrowserPCMOut`
  - signaling queue used by WS write path (`SignalOut`)

### Routing Indexes
- Primary index: `session_id -> Session` for all WebSocket-originated events.
- Secondary index: `Call-ID -> session_id` for SIP callbacks/events so SIP messages resolve to the correct WebSocket session.
- Optional diagnostic index: `remote_rtp_ip:remote_rtp_port -> session_id` for troubleshooting and metrics (not required for correctness).

### Initialization Sequence (`connect`)
1. Parse first JSON message and validate `session_id` + config.
2. Create `Session` object and attach browser endpoint metadata from WS peer.
3. Initialize codec/packetizer state for configured codec set.
4. Initialize SIP stack (transport, TLS/mTLS options, local SIP identity).
5. Reserve/bind local RTP socket(s) and record local RTP port(s).
6. Store session in manager maps and respond with `{"type":"connected","session_id":"..."}`.

### SIP Binding and RTP Port Discovery
- SIP layer is initialized from the first WebSocket `connect` message and remains owned by that session.
- On call establishment (SDP offer/answer):
  - read remote RTP endpoint from SDP (`c=` and `m=audio` port)
  - persist remote endpoint in session state
  - persist Go local RTP endpoint chosen during bind/allocation
- Any SIP event with `Call-ID` must be routed via `callIDToSession` to the corresponding WS connection.

## WebSocket Protocol
Single WebSocket connection carries:
- Text frames: JSON signaling
- Binary frames: PCM audio (16-bit LE, mono, 8000 Hz, 160 samples / 320 bytes)

### Message Ordering
`connect` must be the first JSON message.

### Browser -> Server (JSON)

```json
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
      "ca_cert_pem": "-----BEGIN CERTIFICATE-----...",
      "client_cert_pem": "-----BEGIN CERTIFICATE-----...",
      "client_key_pem": "-----BEGIN PRIVATE KEY-----..."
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
```

Other client messages:
- `{"type":"call","number":"+18005551234"}`
- `{"type":"hangup"}`
- `{"type":"dtmf","digit":"5"}`
- `{"type":"mute","enabled":true}`

### Server -> Browser (JSON)
- `{"type":"connected","session_id":"..."}`
- `{"type":"state","state":"ringing|connected|ended","reason":"..."}`
- `{"type":"error","message":"..."}`

### Binary Audio Frames
- Browser -> server: microphone PCM frame (`320` bytes per message)
- Server -> browser: speaker PCM frame (`320` bytes per message)

## Config Validation Rules
- `session_id`: required valid UUID.
- `sip.server_ip`: required IP/host.
- `sip.transport`: `tls` or `udp`.
- `sip.server_port`: default `5061` for `tls`, `5060` for `udp` if omitted.
- `sip.from_number` and call number: E.164.
- `sip.local_ip`: required when host has multiple interfaces/NAT paths; used for SIP Contact/Via and SDP connection address.
- `media.codecs`: subset of `["pcmu","pcma"]`, at least one.
- `media.ptime_ms`: must be `20`.
- `media.dtmf_payload_type`: must be `101`.
- `media.srtp_mode`: `mandatory` or `disabled`.
- `media.local_ip`: should match `sip.local_ip`; used for RTP/SRTP bind/advertise address in SDP.
- If `tls.use_mtls=true`, require `ca_cert_pem`, `client_cert_pem`, `client_key_pem`.
- Reject invalid configs with `type=error` and close session if `connect` fails.

## `local_ip` Semantics
- `sip.local_ip` defines the source identity advertised for SIP signaling.
- Backend uses `sip.local_ip` to construct SIP URI/Contact/Via host portions so the remote server can route in-dialog requests correctly.
- `media.local_ip` defines the media endpoint address advertised in SDP (`c=` line and media endpoint fields).
- Backend binds RTP/SRTP sockets using local network interfaces and advertises `media.local_ip` in offer/answer so remote media is sent to the expected address.
- In single-interface local dev, `local_ip` may match the machine interface directly.
- In multi-homed or NAT scenarios, `local_ip` should be the reachable/public address expected by the SIP peer; wrong values commonly cause one-way audio or mid-call signaling failures.

## SIP Signaling Behavior
- Direct INVITE to configured server IP/port.
- No registrar/proxy roles on backend.
- Conformant profile:
  - SIP over TLS on TCP `5061`
  - TLS 1.2 only
  - mTLS enabled
  - Session timers `1800` (`Min-SE: 1800`)
- Test profile:
  - SIP over UDP (`5060`) allowed
  - mTLS optional
  - SRTP optional
- DTMF must use RFC2833 payload type `101`.

### Interoperability Constraints
- SIP signaling and media are expected to use public IP addresses for server interop profile.
- Re-INVITE/session timers must be `1800` seconds.
- Dialing format is E.164 (country code + 10-digit DNIS).
- Server may provide pseudo/virtual numbers.
- Area codes `555`, `999`, and `700` are reserved for pseudo numbers.
- Pseudo numbers route only over SIP trunk.

## SDP and Media Negotiation
- Audio codecs: PCMU (`payload 0`) and PCMA (`payload 8`).
- `ptime=20`.
- Include RTP events for DTMF (`101`).
- If SRTP is mandatory, include SDES `a=crypto` lines and negotiate one of:
  - `AES_CM_128_HMAC_SHA1_80`
  - `AES_CM_128_HMAC_SHA1_32`

## Media Pipeline

### Browser -> SIP
1. Receive 320-byte PCM frame from WebSocket.
2. Convert PCM16 to selected G.711 codec (u-law or A-law).
3. Packetize as RTP (20 ms packetization, increasing sequence number/timestamp).
4. Send via RTP or SRTP transport depending on mode.

### SIP -> Browser
1. Receive RTP/SRTP packet.
2. Validate/unwrap SRTP if enabled.
3. Decode G.711 payload to PCM16.
4. Send 320-byte PCM frame to browser over WebSocket binary.

### Pipeline Components (Architecture)
- `PCMIngress`: validates browser binary frame size and pushes PCM frames to encode queue.
- `Encoder`: converts PCM16 LE mono 8kHz frames to negotiated RTP payload codec.
- `RTPPacketizer`: applies payload type, sequence, timestamp, SSRC and emits RTP packets.
- `RTPTransport`: UDP/SRTP send/recv adapters.
- `RTPDepacketizer`: validates RTP payload and extracts codec frames.
- `Decoder`: converts RTP payload codec back to PCM16 for browser playback.
- `PCM Egress`: writes PCM frames to session WebSocket output queue.

## Call State Machine
- `idle` -> `ringing` on active outgoing INVITE progress
- `ringing` -> `connected` on call answer (`200/ACK` complete)
- `connected` -> `ended` on BYE/hangup/error
- `ended` -> `idle` only when a new call starts

## Security Requirements
- TLS 1.2 only in conformant mode.
- Allowed TLS cipher suites:
  - `RSA-with-AES-256-CBC-SHA-256`
  - `RSA-with-AES-128-CBC-SHA-256`
  - `RSA-with-AES-128-CBC-SHA`
  - `TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256`
  - `TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384`
- Client certificate material is supplied as PEM in `connect` and held in memory only.
- Parse cert/key material with `tls.X509KeyPair` and CA bundle with `x509.NewCertPool`.
- Do not persist certificate/private key data to disk.
- Logs must redact secrets (private keys, raw PEM blobs, auth material).

## Logging and Error Handling
- Use `slog` structured logging.
- Include stable fields: `session_id`, `call_id` (if present), `state`, `transport`, `srtp_mode`.
- Emit protocol and validation failures as server `type=error` messages.
- Ensure cleanup on all terminal paths: WebSocket close, SIP failure, media error.

## Cleanup and Teardown
- Teardown is idempotent and can be triggered by:
  - WebSocket disconnect/close
  - SIP dialog termination (`BYE`, cancel, transport failure)
  - unrecoverable RTP/SRTP error
  - explicit session shutdown path
- Teardown steps:
  1. Mark session as closing and cancel session context.
  2. Stop accepting new WS and SIP events for the session.
  3. Close RTP/SRTP sockets and media channels.
  4. Attempt SIP dialog cleanup (send/handle BYE when appropriate).
  5. Close WebSocket connection.
  6. Remove `session_id` and `Call-ID` index entries from manager.
  7. Emit final structured log with reason and resource cleanup status.

## Concurrency
- Session maps protected by mutex (`sync.RWMutex`).
- Per-session goroutines:
  - `ws-read`: consumes WS frames and dispatches signaling/audio.
  - `ws-write`: serializes server->browser JSON and binary frames.
  - `sip-events`: handles SIP callbacks and state transitions.
  - `rtp-read`: receives RTP/SRTP packets from SIP peer.
  - `rtp-write`: transmits encoded RTP/SRTP to SIP peer.
  - `session-supervisor`: waits on context cancellation and orchestrates teardown.
- Queue topology:
  - uplink pipeline: WS binary -> `Uplink.BrowserPCMIn` -> encoder/packetizer -> `Uplink.OutboundRTP` -> RTP transport
  - downlink pipeline: RTP transport -> `Downlink.InboundRTP` -> depacketizer/decoder -> `Downlink.BrowserPCMOut` -> WS binary writer
  - signaling queue: SIP events -> `SignalOut` -> WS JSON writer
- Backpressure policy (required):
  - bounded queues with drop-oldest strategy for stale audio frames
  - signaling messages should be lossless when possible; fail session on persistent write failure

## Acceptance Tests
- WebSocket `connect` handshake and invalid-config rejection.
- Call flow: `INVITE -> 200 -> ACK -> BYE`.
- Audio round trip (PCM frame in/out shape and timing at 20 ms).
- Codec correctness for PCMU/PCMA encode/decode.
- SRTP negotiation success and decryption failure handling.
- DTMF send path with PT 101.
- Multi-session isolation (`session_id` separation, independent call state).
