package web

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"voice-client-go/internal/media"
	"voice-client-go/internal/session"
	"voice-client-go/internal/sip"
)

const (
	callStateIdle      = "idle"
	callStateRinging   = "ringing"
	callStateConnected = "connected"
	callStateEnded     = "ended"

	pcmFrameBytes = 320

	// Go does not expose some legacy RSA constants in all distributions.
	// Keep explicit IANA IDs for the required interoperability profile.
	tlsRSAWithAES128CBCSHA    uint16 = 0x002f
	tlsRSAWithAES128CBCSHA256 uint16 = 0x003c
	tlsRSAWithAES256CBCSHA256 uint16 = 0x003d
)

var (
	uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)
	e164Pattern = regexp.MustCompile(`^\+[1-9][0-9]{7,14}$`)
)

type incomingMessage struct {
	Type      string                `json:"type"`
	SessionID string                `json:"session_id,omitempty"`
	Config    session.SessionConfig `json:"config,omitempty"`
	Number    string                `json:"number,omitempty"`
	Digit     string                `json:"digit,omitempty"`
	Enabled   bool                  `json:"enabled,omitempty"`
}

type connectedMessage struct {
	Type      string `json:"type"`
	SessionID string `json:"session_id"`
}

type stateMessage struct {
	Type   string `json:"type"`
	State  string `json:"state"`
	Reason string `json:"reason,omitempty"`
}

type errorMessage struct {
	Type    string `json:"type"`
	Message string `json:"message"`
}

func wsHandler(logger *slog.Logger, sessions *session.Manager) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := acceptWebSocket(w, r)
		if err != nil {
			logger.Warn("websocket upgrade failed", "error", err, "remote", r.RemoteAddr)
			http.Error(w, "websocket upgrade failed", http.StatusBadRequest)
			return
		}
		defer conn.Close()

		var active *session.Session
		defer func() {
			if active != nil {
				_ = sessions.SetCallState(active.SessionID, callStateEnded, "session disconnected")
				sessions.Delete(active.SessionID)
			}
		}()

		for {
			opcode, payload, err := conn.ReadMessage()
			if err != nil {
				if !errors.Is(err, errWebSocketClosed) {
					logger.Info("websocket closed", "remote", r.RemoteAddr, "error", err)
				}
				return
			}

			switch opcode {
			case wsOpText:
				var msg incomingMessage
				if err := json.Unmarshal(payload, &msg); err != nil {
					_ = writeJSON(conn, errorMessage{Type: "error", Message: "invalid JSON message"})
					continue
				}

				if active == nil {
					if msg.Type != "connect" {
						_ = writeJSON(conn, errorMessage{Type: "error", Message: "first message must be connect"})
						continue
					}
					active, err = handleConnect(logger, sessions, conn, r.RemoteAddr, msg)
					if err != nil {
						_ = writeJSON(conn, errorMessage{Type: "error", Message: err.Error()})
						return
					}
					continue
				}

				if msg.Type == "connect" {
					_ = enqueueSignal(active.Pipelines.Lifecycle.Ctx, active.Pipelines.SignalOut, errorMessage{
						Type:    "error",
						Message: "already connected",
					})
					continue
				}

				if err := handleSignaling(logger, sessions, active, msg); err != nil {
					_ = enqueueSignal(active.Pipelines.Lifecycle.Ctx, active.Pipelines.SignalOut, errorMessage{
						Type:    "error",
						Message: err.Error(),
					})
				}

			case wsOpBinary:
				if active == nil {
					continue
				}
				if len(payload) != pcmFrameBytes {
					_ = enqueueSignal(active.Pipelines.Lifecycle.Ctx, active.Pipelines.SignalOut, errorMessage{
						Type:    "error",
						Message: "invalid audio frame size: expected 320 bytes",
					})
					continue
				}
				if !canAcceptAudio(sessions, active.SessionID) {
					continue
				}
				frame := append([]byte(nil), payload...)
				enqueueDropOldest(active.Pipelines.Uplink.BrowserPCMIn, frame)
			}
		}
	})
}

func handleConnect(
	logger *slog.Logger,
	sessions *session.Manager,
	conn *wsConn,
	remoteAddr string,
	msg incomingMessage,
) (*session.Session, error) {
	if err := validateConnectMessage(msg); err != nil {
		return nil, err
	}
	if err := normalizeConfig(&msg.Config); err != nil {
		return nil, err
	}

	remote := parseRemote(remoteAddr)
	s, err := sessions.Create(msg.SessionID, msg.Config, session.BrowserEndpoint{
		RemoteAddr: remoteAddr,
		RemoteIP:   remote.ip,
		RemotePort: remote.port,
		WS:         conn,
	})
	if err != nil {
		return nil, err
	}

	tlsCfg, err := buildSIPTLSConfig(msg.Config)
	if err != nil {
		sessions.Delete(msg.SessionID)
		return nil, err
	}

	sipClient := sip.NewClient(sip.Config{
		ServerIP:   msg.Config.SIP.ServerIP,
		ServerPort: msg.Config.SIP.ServerPort,
		Transport:  msg.Config.SIP.Transport,
		LocalIP:    msg.Config.SIP.LocalIP,
		FromNumber: msg.Config.SIP.FromNumber,
		UseMTLS:    msg.Config.TLS.UseMTLS,
		TLSConfig:  tlsCfg,
	})
	sipClient.SetOnRemoteBye(func() {
		_ = sessions.SetCallState(msg.SessionID, callStateEnded, "remote hangup")
		_ = enqueueSignal(s.Pipelines.Lifecycle.Ctx, s.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: "remote hangup",
		})
	})
	if err := sipClient.Start(); err != nil {
		sessions.Delete(msg.SessionID)
		return nil, fmt.Errorf("failed to initialize sip client: %w", err)
	}
	sessions.SetSIPClient(msg.SessionID, sipClient)

	// Reserve a local RTP socket and store its bound port.
	sock, endpoint, err := allocateLocalRTP(msg.Config.Media.LocalIP)
	if err != nil {
		sessions.Delete(msg.SessionID)
		return nil, fmt.Errorf("failed to allocate local rtp socket: %w", err)
	}
	sessions.SetLocalRTP(msg.SessionID, endpoint, sock)

	codecPrefs, err := parseConfiguredCodecs(msg.Config.Media.Codecs)
	if err != nil {
		sessions.Delete(msg.SessionID)
		return nil, err
	}
	codec := codecPrefs[0]
	payloadType, _ := media.PayloadTypeForCodec(codec)
	g711, _ := media.NewG711Codec(codec)
	rtpPipeline := media.NewRTPPipeline(endpoint.IP, endpoint.Port, payloadType)
	sessions.SetMediaStack(
		msg.SessionID,
		codec,
		payloadType,
		uint8(msg.Config.Media.DTMFPayloadType),
		g711,
		g711,
		rtpPipeline,
	)
	sessions.SetSRTP(msg.SessionID, strings.EqualFold(msg.Config.Media.SRTPMode, "mandatory"), nil, nil)

	go wsWriteLoop(logger, conn, sessions, msg.SessionID)
	go uplinkLoop(logger, sessions, msg.SessionID)
	go downlinkLoop(logger, sessions, msg.SessionID)
	go rtpReadLoop(logger, sessions, msg.SessionID)

	if err := enqueueSignal(s.Pipelines.Lifecycle.Ctx, s.Pipelines.SignalOut, connectedMessage{
		Type:      "connected",
		SessionID: s.SessionID,
	}); err != nil {
		sessions.Delete(msg.SessionID)
		return nil, err
	}
	if err := enqueueSignal(s.Pipelines.Lifecycle.Ctx, s.Pipelines.SignalOut, stateMessage{
		Type:  "state",
		State: callStateIdle,
	}); err != nil {
		sessions.Delete(msg.SessionID)
		return nil, err
	}

	logger.Info(
		"session connected",
		"session_id", s.SessionID,
		"remote_ip", remote.ip,
		"remote_port", remote.port,
		"local_rtp_port", endpoint.Port,
		"sip_transport", s.Config.SIP.Transport,
		"srtp_mode", s.Config.Media.SRTPMode,
	)
	return s, nil
}

func handleSignaling(logger *slog.Logger, sessions *session.Manager, s *session.Session, msg incomingMessage) error {
	switch msg.Type {
	case "call":
		number := strings.TrimSpace(msg.Number)
		if !e164Pattern.MatchString(number) {
			return errors.New("call number must be E.164")
		}
		snap, ok := sessions.Snapshot(s.SessionID)
		if !ok {
			return errors.New("session disappeared")
		}
		if snap.CallState == callStateConnected || snap.CallState == callStateRinging {
			return errors.New("call already in progress")
		}

		_ = sessions.SetCallState(s.SessionID, callStateRinging, "dialing")
		if err := enqueueSignal(s.Pipelines.Lifecycle.Ctx, s.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateRinging,
			Reason: "dialing",
		}); err != nil {
			return err
		}

		go placeCall(logger, sessions, s.SessionID, number)
		return nil

	case "hangup":
		snap, ok := sessions.Snapshot(s.SessionID)
		if !ok {
			return errors.New("session disappeared")
		}
		if snap.SIP.Client != nil {
			ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
			_ = snap.SIP.Client.Bye(ctx)
			cancel()
		}
		_ = sessions.SetCallState(s.SessionID, callStateEnded, "hangup requested")
		return enqueueSignal(s.Pipelines.Lifecycle.Ctx, s.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: "hangup requested",
		})

	case "dtmf":
		digit := strings.TrimSpace(msg.Digit)
		if digit == "" {
			return errors.New("dtmf digit is required")
		}
		if err := sendDTMF(logger, sessions, s.SessionID, digit); err != nil {
			return err
		}
		return nil

	case "mute":
		sessions.SetMuted(s.SessionID, msg.Enabled)
		logger.Info("mute updated", "session_id", s.SessionID, "enabled", msg.Enabled)
		return nil
	}
	return fmt.Errorf("unsupported message type: %s", msg.Type)
}

func placeCall(logger *slog.Logger, sessions *session.Manager, sessionID, number string) {
	snap, ok := sessions.Snapshot(sessionID)
	if !ok {
		return
	}

	codecPrefs, err := parseConfiguredCodecs(snap.Config.Media.Codecs)
	if err != nil {
		_ = sessions.SetCallState(sessionID, callStateEnded, err.Error())
		_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: err.Error(),
		})
		return
	}

	offer, localSDES, err := sip.BuildOffer(
		snap.Config.Media.LocalIP,
		snap.Media.LocalRTP.Port,
		codecPrefs,
		snap.Config.Media.SRTPMode,
	)
	if err != nil {
		_ = sessions.SetCallState(sessionID, callStateEnded, err.Error())
		_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: err.Error(),
		})
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()

	if snap.SIP.Client == nil {
		_ = sessions.SetCallState(sessionID, callStateEnded, "sip client unavailable")
		return
	}
	result, err := snap.SIP.Client.Invite(ctx, number, offer)
	if err != nil {
		_ = sessions.SetCallState(sessionID, callStateEnded, err.Error())
		_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: err.Error(),
		})
		return
	}

	if !codecAllowed(result.RemoteSDP.Codec, codecPrefs) {
		reason := fmt.Sprintf("remote selected unsupported codec: %s", result.RemoteSDP.Codec)
		_ = sessions.SetCallState(sessionID, callStateEnded, reason)
		_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: reason,
		})
		return
	}
	negotiatedCodec, err := media.NewG711Codec(result.RemoteSDP.Codec)
	if err != nil {
		_ = sessions.SetCallState(sessionID, callStateEnded, err.Error())
		_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: err.Error(),
		})
		return
	}

	sessions.SetCallID(sessionID, result.CallID)
	_ = sessions.BindCallID(sessionID, result.CallID)

	sessions.SetRemoteRTP(sessionID, session.RTPEndpoint{
		IP:   result.RemoteSDP.RemoteIP,
		Port: result.RemoteSDP.RemotePort,
	})

	_ = sessions.Update(sessionID, func(ss *session.Session) {
		ss.Media.PayloadType = result.RemoteSDP.PayloadType
		ss.Media.DTMFPayloadType = result.RemoteSDP.DTMFPayloadType
		ss.Media.Codec = result.RemoteSDP.Codec
		ss.Media.Encoder = negotiatedCodec
		ss.Media.Decoder = negotiatedCodec
		if ss.Media.RTP != nil {
			ss.Media.RTP.PayloadType = result.RemoteSDP.PayloadType
			ss.Media.RTP.SetRemote(result.RemoteSDP.RemoteIP, result.RemoteSDP.RemotePort)
		}
	})

	if strings.EqualFold(snap.Config.Media.SRTPMode, "mandatory") {
		if localSDES == nil || result.RemoteSDES == nil {
			_ = sessions.SetCallState(sessionID, callStateEnded, "srtp negotiation failed")
			_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
				Type:   "state",
				State:  callStateEnded,
				Reason: "srtp negotiation failed",
			})
			return
		}
		srtpPipeline, err := media.NewSRTPPipeline(*localSDES, *result.RemoteSDES)
		if err != nil {
			_ = sessions.SetCallState(sessionID, callStateEnded, "srtp init failed")
			_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
				Type:   "state",
				State:  callStateEnded,
				Reason: "srtp init failed",
			})
			return
		}
		sessions.SetSRTP(sessionID, true, localSDES, srtpPipeline)
	}

	_ = sessions.SetCallState(sessionID, callStateConnected, "")
	_ = enqueueSignal(snap.Pipelines.Lifecycle.Ctx, snap.Pipelines.SignalOut, stateMessage{
		Type:  "state",
		State: callStateConnected,
	})
	logger.Info(
		"sip call connected",
		"session_id", sessionID,
		"call_id", result.CallID,
		"remote_rtp_ip", result.RemoteSDP.RemoteIP,
		"remote_rtp_port", result.RemoteSDP.RemotePort,
	)
}

func sendDTMF(logger *slog.Logger, sessions *session.Manager, sessionID, digit string) error {
	event, err := media.ParseDTMFDigit(digit)
	if err != nil {
		return err
	}

	snap, ok := sessions.Snapshot(sessionID)
	if !ok {
		return errors.New("session disappeared")
	}
	if snap.CallState != callStateConnected {
		return errors.New("call is not connected")
	}
	if snap.Media.RTP == nil || snap.Media.RTPSocket == nil {
		return errors.New("media pipeline unavailable")
	}
	if snap.Media.RemoteRTP.Port == 0 || strings.TrimSpace(snap.Media.RemoteRTP.IP) == "" {
		return errors.New("remote RTP endpoint unavailable")
	}
	remoteIP := net.ParseIP(snap.Media.RemoteRTP.IP)
	if remoteIP == nil {
		return errors.New("invalid remote RTP IP")
	}

	sendEvent := func(duration uint16, end bool, marker bool, ts uint32) error {
		payload := media.BuildRFC2833Payload(event, 10, end, duration)
		packet, err := snap.Media.RTP.PacketizeEvent(payload, snap.Media.DTMFPayloadType, marker, ts)
		if err != nil {
			return err
		}
		if snap.Media.SRTPEnabled && snap.Media.SRTP != nil && snap.Media.SRTP.Send != nil {
			h, err := media.PeekRTPHeader(packet)
			if err != nil {
				return err
			}
			packet, err = snap.Media.SRTP.Send.EncryptRTP(nil, packet, &h)
			if err != nil {
				return err
			}
		}
		_, err = snap.Media.RTPSocket.WriteToUDP(packet, &net.UDPAddr{
			IP:   remoteIP,
			Port: snap.Media.RemoteRTP.Port,
		})
		return err
	}

	startTS := snap.Media.RTP.CurrentTimestamp()
	if err := sendEvent(160, false, true, startTS); err != nil {
		return err
	}
	if err := sendEvent(320, false, false, startTS); err != nil {
		return err
	}
	if err := sendEvent(480, true, false, startTS); err != nil {
		return err
	}
	// Repeat the final end packet to improve interoperability.
	if err := sendEvent(480, true, false, startTS); err != nil {
		return err
	}
	if err := sendEvent(480, true, false, startTS); err != nil {
		return err
	}

	logger.Info("dtmf sent", "session_id", sessionID, "digit", digit, "event", event)
	return nil
}

func wsWriteLoop(logger *slog.Logger, conn *wsConn, sessions *session.Manager, sessionID string) {
	for {
		snap, ok := sessions.Snapshot(sessionID)
		if !ok {
			return
		}

		ctx := snap.Pipelines.Lifecycle.Ctx
		select {
		case <-ctx.Done():
			return
		case signal, ok := <-snap.Pipelines.SignalOut:
			if !ok {
				return
			}
			if err := conn.WriteText(signal); err != nil {
				logger.Info("ws write (signal) failed", "session_id", sessionID, "error", err)
				sessions.Delete(sessionID)
				return
			}
		case pcm, ok := <-snap.Pipelines.Downlink.BrowserPCMOut:
			if !ok {
				return
			}
			if err := conn.WriteBinary(pcm); err != nil {
				logger.Info("ws write (audio) failed", "session_id", sessionID, "error", err)
				sessions.Delete(sessionID)
				return
			}
		}
	}
}

func uplinkLoop(logger *slog.Logger, sessions *session.Manager, sessionID string) {
	for {
		snap, ok := sessions.Snapshot(sessionID)
		if !ok {
			return
		}
		select {
		case <-snap.Pipelines.Lifecycle.Ctx.Done():
			return
		case frame := <-snap.Pipelines.Uplink.BrowserPCMIn:
			if len(frame) != pcmFrameBytes {
				continue
			}
			if snap.CallState != callStateConnected || snap.Muted {
				continue
			}
			if snap.Media.Encoder == nil || snap.Media.RTP == nil || snap.Media.RTPSocket == nil {
				continue
			}
			encoded, err := snap.Media.Encoder.EncodePCM(frame)
			if err != nil {
				logger.Warn("pcm encode failed", "session_id", sessionID, "error", err)
				continue
			}
			packet, err := snap.Media.RTP.Packetize(encoded)
			if err != nil {
				logger.Warn("rtp packetize failed", "session_id", sessionID, "error", err)
				continue
			}
			if snap.Media.SRTPEnabled && snap.Media.SRTP != nil && snap.Media.SRTP.Send != nil {
				h, err := media.PeekRTPHeader(packet)
				if err == nil {
					packet, err = snap.Media.SRTP.Send.EncryptRTP(nil, packet, &h)
				}
				if err != nil {
					logger.Warn("srtp encrypt failed", "session_id", sessionID, "error", err)
					continue
				}
			}

			if snap.Media.RemoteRTP.Port == 0 {
				continue
			}
			remoteIP := net.ParseIP(snap.Media.RemoteRTP.IP)
			if remoteIP == nil {
				continue
			}
			_, err = snap.Media.RTPSocket.WriteToUDP(packet, &net.UDPAddr{
				IP:   remoteIP,
				Port: snap.Media.RemoteRTP.Port,
			})
			if err != nil {
				logger.Warn("rtp send failed", "session_id", sessionID, "error", err)
			}
		}
	}
}

func downlinkLoop(logger *slog.Logger, sessions *session.Manager, sessionID string) {
	for {
		snap, ok := sessions.Snapshot(sessionID)
		if !ok {
			return
		}
		select {
		case <-snap.Pipelines.Lifecycle.Ctx.Done():
			return
		case payload := <-snap.Pipelines.Downlink.InboundRTP:
			if snap.CallState != callStateConnected {
				continue
			}
			packetBytes := payload
			if snap.Media.SRTPEnabled && snap.Media.SRTP != nil && snap.Media.SRTP.Recv != nil {
				h, err := media.PeekRTPHeader(packetBytes)
				if err != nil {
					continue
				}
				packetBytes, err = snap.Media.SRTP.Recv.DecryptRTP(nil, packetBytes, &h)
				if err != nil {
					continue
				}
			}

			if snap.Media.RTP == nil || snap.Media.Decoder == nil {
				continue
			}
			packet, err := snap.Media.RTP.Depacketize(packetBytes)
			if err != nil {
				continue
			}
			pcm, err := snap.Media.Decoder.DecodeToPCM(packet.Payload)
			if err != nil {
				continue
			}
			if len(pcm) != pcmFrameBytes {
				continue
			}
			enqueueDropOldest(snap.Pipelines.Downlink.BrowserPCMOut, pcm)
		}
	}
}

func rtpReadLoop(logger *slog.Logger, sessions *session.Manager, sessionID string) {
	buf := make([]byte, 4096)
	for {
		snap, ok := sessions.Snapshot(sessionID)
		if !ok {
			return
		}
		if snap.Media.RTPSocket == nil {
			select {
			case <-snap.Pipelines.Lifecycle.Ctx.Done():
				return
			case <-time.After(200 * time.Millisecond):
				continue
			}
		}

		_ = snap.Media.RTPSocket.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, _, err := snap.Media.RTPSocket.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				select {
				case <-snap.Pipelines.Lifecycle.Ctx.Done():
					return
				default:
					continue
				}
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			logger.Warn("rtp read failed", "session_id", sessionID, "error", err)
			continue
		}
		payload := append([]byte(nil), buf[:n]...)
		enqueueDropOldest(snap.Pipelines.Downlink.InboundRTP, payload)
	}
}

func canAcceptAudio(sessions *session.Manager, sessionID string) bool {
	s, ok := sessions.Snapshot(sessionID)
	if !ok {
		return false
	}
	return s.CallState == callStateConnected && !s.Muted
}

func allocateLocalRTP(localIP string) (*net.UDPConn, session.RTPEndpoint, error) {
	parseIP := net.ParseIP(strings.TrimSpace(localIP))
	addr := &net.UDPAddr{IP: parseIP, Port: 0}
	sock, err := net.ListenUDP("udp", addr)
	if err != nil {
		addr = &net.UDPAddr{Port: 0}
		sock, err = net.ListenUDP("udp", addr)
		if err != nil {
			return nil, session.RTPEndpoint{}, err
		}
	}
	local := sock.LocalAddr().(*net.UDPAddr)
	return sock, session.RTPEndpoint{
		IP:   local.IP.String(),
		Port: local.Port,
	}, nil
}

func validateConnectMessage(msg incomingMessage) error {
	if msg.Type != "connect" {
		return errors.New("first message must be type=connect")
	}
	if !uuidPattern.MatchString(msg.SessionID) {
		return errors.New("session_id must be a valid UUID")
	}
	return nil
}

func normalizeConfig(cfg *session.SessionConfig) error {
	cfg.SIP.Transport = strings.ToLower(strings.TrimSpace(cfg.SIP.Transport))
	if cfg.SIP.Transport == "" {
		cfg.SIP.Transport = "tls"
	}
	if cfg.SIP.Transport != "tls" && cfg.SIP.Transport != "udp" {
		return errors.New("sip.transport must be tls or udp")
	}
	if cfg.SIP.ServerPort == 0 {
		if cfg.SIP.Transport == "udp" {
			cfg.SIP.ServerPort = 5060
		} else {
			cfg.SIP.ServerPort = 5061
		}
	}
	if strings.TrimSpace(cfg.SIP.ServerIP) == "" {
		return errors.New("sip.server_ip is required")
	}
	cfg.SIP.FromNumber = strings.TrimSpace(cfg.SIP.FromNumber)
	if !e164Pattern.MatchString(cfg.SIP.FromNumber) {
		return errors.New("sip.from_number must be E.164")
	}

	if cfg.Media.PtimeMS == 0 {
		cfg.Media.PtimeMS = 20
	}
	if cfg.Media.PtimeMS != 20 {
		return errors.New("media.ptime_ms must be 20")
	}
	if cfg.Media.DTMFPayloadType == 0 {
		cfg.Media.DTMFPayloadType = 101
	}
	if cfg.Media.DTMFPayloadType != 101 {
		return errors.New("media.dtmf_payload_type must be 101")
	}

	cfg.Media.SRTPMode = strings.ToLower(strings.TrimSpace(cfg.Media.SRTPMode))
	if cfg.Media.SRTPMode == "" {
		cfg.Media.SRTPMode = "mandatory"
	}
	if cfg.Media.SRTPMode != "mandatory" && cfg.Media.SRTPMode != "disabled" {
		return errors.New("media.srtp_mode must be mandatory or disabled")
	}

	if len(cfg.Media.Codecs) == 0 {
		cfg.Media.Codecs = []string{"pcmu", "pcma"}
	}
	validatedCodecs := make([]string, 0, len(cfg.Media.Codecs))
	seen := map[string]bool{}
	for _, c := range cfg.Media.Codecs {
		cc := strings.ToLower(strings.TrimSpace(c))
		if seen[cc] {
			continue
		}
		if _, err := media.ParseCodec(cc); err != nil {
			return fmt.Errorf("unsupported media codec: %s", c)
		}
		seen[cc] = true
		validatedCodecs = append(validatedCodecs, cc)
	}
	cfg.Media.Codecs = validatedCodecs

	cfg.SIP.LocalIP = strings.TrimSpace(cfg.SIP.LocalIP)
	cfg.Media.LocalIP = strings.TrimSpace(cfg.Media.LocalIP)
	if cfg.SIP.LocalIP == "" {
		cfg.SIP.LocalIP = "127.0.0.1"
	}
	if cfg.Media.LocalIP == "" {
		cfg.Media.LocalIP = cfg.SIP.LocalIP
	}

	if cfg.TLS.UseMTLS {
		if strings.TrimSpace(cfg.TLS.CACertPEM) == "" ||
			strings.TrimSpace(cfg.TLS.ClientCertPEM) == "" ||
			strings.TrimSpace(cfg.TLS.ClientKeyPEM) == "" {
			return errors.New("mTLS enabled but certificate fields are missing")
		}
	}
	return nil
}

func parseConfiguredCodecs(raw []string) ([]media.Codec, error) {
	if len(raw) == 0 {
		return nil, errors.New("media.codecs must include at least one codec")
	}
	out := make([]media.Codec, 0, len(raw))
	seen := map[media.Codec]bool{}
	for _, c := range raw {
		codec, err := media.ParseCodec(c)
		if err != nil {
			return nil, fmt.Errorf("unsupported media codec: %s", c)
		}
		if seen[codec] {
			continue
		}
		seen[codec] = true
		out = append(out, codec)
	}
	if len(out) == 0 {
		return nil, errors.New("media.codecs must include at least one codec")
	}
	return out, nil
}

func codecAllowed(codec media.Codec, allowed []media.Codec) bool {
	for _, c := range allowed {
		if c == codec {
			return true
		}
	}
	return false
}

func buildSIPTLSConfig(cfg session.SessionConfig) (*tls.Config, error) {
	if !strings.EqualFold(cfg.SIP.Transport, "tls") {
		return nil, nil
	}

	tlsCfg := &tls.Config{
		MinVersion: tls.VersionTLS12,
		MaxVersion: tls.VersionTLS12,
		CipherSuites: []uint16{
			tlsRSAWithAES256CBCSHA256,
			tlsRSAWithAES128CBCSHA256,
			tlsRSAWithAES128CBCSHA,
			tls.TLS_ECDHE_RSA_WITH_AES_128_GCM_SHA256,
			tls.TLS_ECDHE_RSA_WITH_AES_256_GCM_SHA384,
		},
		ServerName: cfg.SIP.ServerIP,
	}

	if strings.TrimSpace(cfg.TLS.CACertPEM) != "" {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM([]byte(cfg.TLS.CACertPEM)) {
			return nil, errors.New("failed to parse CA certificate PEM")
		}
		tlsCfg.RootCAs = pool
	}

	if cfg.TLS.UseMTLS {
		cert, err := tls.X509KeyPair([]byte(cfg.TLS.ClientCertPEM), []byte(cfg.TLS.ClientKeyPEM))
		if err != nil {
			return nil, fmt.Errorf("invalid client cert/key pair: %w", err)
		}
		tlsCfg.Certificates = []tls.Certificate{cert}
	}
	return tlsCfg, nil
}

func enqueueSignal(ctx context.Context, ch chan []byte, message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	timer := time.NewTimer(2 * time.Second)
	defer timer.Stop()

	select {
	case ch <- data:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errors.New("signaling queue backpressure")
	}
}

func writeJSON(conn *wsConn, message any) error {
	data, err := json.Marshal(message)
	if err != nil {
		return err
	}
	return conn.WriteText(data)
}

func enqueueDropOldest(ch chan []byte, payload []byte) {
	select {
	case ch <- payload:
	default:
		select {
		case <-ch:
		default:
		}
		select {
		case ch <- payload:
		default:
		}
	}
}

type remoteInfo struct {
	ip   string
	port int
}

func parseRemote(remoteAddr string) remoteInfo {
	host, portStr, err := net.SplitHostPort(remoteAddr)
	if err != nil {
		return remoteInfo{}
	}
	port, _ := net.LookupPort("tcp", portStr)
	return remoteInfo{ip: host, port: port}
}
