# voice-client-go

A toy browser-based SIP voice client. Go backend handles SIP signaling and RTP/SRTP media; vanilla JS frontend captures mic audio and plays back speaker audio via Web Audio APIs. Everything connects over a single WebSocket.

## What it does

- Browser ↔ Go backend ↔ SIP server, two-way voice
- G.711 μ-law / A-law codecs, 20 ms ptime
- Optional mTLS + SRTP (SDES) for the conformant security profile
- DTMF via RFC 2833 (PT 101)
- Multiple concurrent sessions (UUID-based, in-memory only)

## Quick start

```bash
go build -o voice-client ./cmd/server
./voice-client --addr :2222
```

Open `http://localhost:2222`, fill in the config, and click **Connect**.

For frontend development with live-reload of static files:

```bash
./voice-client --addr :2222 --static ./internal/web/static
```

## Project layout

```
cmd/server/main.go          # entrypoint
internal/web/               # HTTP + WebSocket handlers, embedded static files
internal/session/           # in-memory session manager
internal/sip/               # SIP client (sipgo), SDP build/parse
internal/media/             # RTP, SRTP, G.711 codec, DTMF
```

## Not goals

Video, call transfer, conferencing, persistence, authentication — none of that. This is a learning project.
