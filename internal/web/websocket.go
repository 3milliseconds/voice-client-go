package web

import (
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"voice-client-go/internal/session"
	"voice-client-go/internal/sip"
)

const (
	callStateIdle      = "idle"
	callStateRinging   = "ringing"
	callStateConnected = "connected"
	callStateEnded     = "ended"
)

var uuidPattern = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

type incomingMessage struct {
	Type      string                 `json:"type"`
	SessionID string                 `json:"session_id,omitempty"`
	Config    session.SessionConfig  `json:"config,omitempty"`
	Number    string                 `json:"number,omitempty"`
	Digit     string                 `json:"digit,omitempty"`
	Enabled   bool                   `json:"enabled,omitempty"`
	RTPIP     string                 `json:"rtp_ip,omitempty"`
	RTPPort   int                    `json:"rtp_port,omitempty"`
	Meta      map[string]interface{} `json:"meta,omitempty"`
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

		for {
			opcode, payload, err := conn.ReadMessage()
			if err != nil {
				if !errors.Is(err, errWebSocketClosed) {
					logger.Info("websocket closed", "remote", r.RemoteAddr, "error", err)
				}
				break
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
					enqueueSignal(active.Pipelines.SignalOut, errorMessage{Type: "error", Message: "already connected"})
					continue
				}

				handleSignaling(logger, sessions, active, msg)

			case wsOpBinary:
				if active == nil {
					continue
				}
				if !canAcceptAudio(sessions, active.SessionID) {
					continue
				}
				frame := append([]byte(nil), payload...)
				enqueueDropOldest(active.Pipelines.Uplink.BrowserPCMIn, frame)
			}
		}

		if active != nil {
			_ = sessions.SetCallState(active.SessionID, callStateEnded, "session disconnected")
			sessions.Delete(active.SessionID)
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

	// Initialize SIP placeholder from the connect message.
	sipClient := sip.NewClient(sip.Config{
		ServerIP:   msg.Config.SIP.ServerIP,
		ServerPort: msg.Config.SIP.ServerPort,
		Transport:  msg.Config.SIP.Transport,
		LocalIP:    msg.Config.SIP.LocalIP,
		UseMTLS:    msg.Config.TLS.UseMTLS,
	})
	if err := sipClient.Start(); err != nil {
		sessions.Delete(msg.SessionID)
		return nil, fmt.Errorf("failed to initialize sip client: %w", err)
	}
	sessions.SetSIPClient(msg.SessionID, sipClient)

	// Reserve a local RTP socket and store its bound port.
	if sock, endpoint, err := allocateLocalRTP(msg.Config.Media.LocalIP); err == nil {
		sessions.SetLocalRTP(msg.SessionID, endpoint, sock)
	} else {
		logger.Warn("unable to allocate local RTP socket", "session_id", msg.SessionID, "error", err)
	}

	// Optional remote RTP endpoint override (useful for local bridge tests).
	if msg.RTPPort > 0 && msg.RTPIP != "" {
		sessions.SetRemoteRTP(msg.SessionID, session.RTPEndpoint{IP: msg.RTPIP, Port: msg.RTPPort})
	}

	go wsWriteLoop(logger, conn, s)
	go uplinkLoop(logger, s)
	go downlinkLoop(logger, s)
	if s.Media.RTPSocket != nil {
		go rtpReadLoop(logger, s)
	}

	enqueueSignal(s.Pipelines.SignalOut, connectedMessage{
		Type:      "connected",
		SessionID: s.SessionID,
	})
	enqueueSignal(s.Pipelines.SignalOut, stateMessage{
		Type:  "state",
		State: callStateIdle,
	})

	logger.Info(
		"session connected",
		"session_id", s.SessionID,
		"remote_ip", remote.ip,
		"remote_port", remote.port,
		"local_rtp_port", s.Media.LocalRTP.Port,
		"sip_transport", s.Config.SIP.Transport,
		"srtp_mode", s.Config.Media.SRTPMode,
	)
	return s, nil
}

func handleSignaling(logger *slog.Logger, sessions *session.Manager, s *session.Session, msg incomingMessage) {
	switch msg.Type {
	case "call":
		number := strings.TrimSpace(msg.Number)
		if number == "" {
			enqueueSignal(s.Pipelines.SignalOut, errorMessage{Type: "error", Message: "call number is required"})
			return
		}

		callID := generateCallID(s.SessionID)
		sessions.SetCallID(s.SessionID, callID)
		if err := sessions.BindCallID(s.SessionID, callID); err != nil {
			enqueueSignal(s.Pipelines.SignalOut, errorMessage{Type: "error", Message: "failed to bind call routing"})
			return
		}

		sessions.SetCallState(s.SessionID, callStateRinging, "dialing "+number)
		enqueueSignal(s.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateRinging,
			Reason: "dialing",
		})

		// Simulated connect transition for frontend and pipeline testing.
		go func() {
			timer := time.NewTimer(750 * time.Millisecond)
			defer timer.Stop()
			select {
			case <-s.Pipelines.Lifecycle.Ctx.Done():
				return
			case <-timer.C:
				snap, ok := sessions.Snapshot(s.SessionID)
				if !ok || snap.CallState != callStateRinging {
					return
				}
				sessions.SetCallState(s.SessionID, callStateConnected, "")
				enqueueSignal(s.Pipelines.SignalOut, stateMessage{
					Type:  "state",
					State: callStateConnected,
				})
			}
		}()

	case "hangup":
		sessions.SetCallState(s.SessionID, callStateEnded, "hangup requested")
		enqueueSignal(s.Pipelines.SignalOut, stateMessage{
			Type:   "state",
			State:  callStateEnded,
			Reason: "hangup requested",
		})

	case "dtmf":
		if msg.Digit == "" {
			enqueueSignal(s.Pipelines.SignalOut, errorMessage{Type: "error", Message: "dtmf digit is required"})
			return
		}
		logger.Info("dtmf received", "session_id", s.SessionID, "digit", msg.Digit)

	case "mute":
		sessions.SetMuted(s.SessionID, msg.Enabled)
		logger.Info("mute updated", "session_id", s.SessionID, "enabled", msg.Enabled)

	default:
		enqueueSignal(s.Pipelines.SignalOut, errorMessage{
			Type:    "error",
			Message: "unsupported message type: " + msg.Type,
		})
	}
}

func wsWriteLoop(logger *slog.Logger, conn *wsConn, s *session.Session) {
	ctx := s.Pipelines.Lifecycle.Ctx
	for {
		select {
		case <-ctx.Done():
			return
		case signal, ok := <-s.Pipelines.SignalOut:
			if !ok {
				return
			}
			if err := conn.WriteText(signal); err != nil {
				logger.Info("ws write (signal) failed", "session_id", s.SessionID, "error", err)
				return
			}
		case pcm, ok := <-s.Pipelines.Downlink.BrowserPCMOut:
			if !ok {
				return
			}
			if err := conn.WriteBinary(pcm); err != nil {
				logger.Info("ws write (audio) failed", "session_id", s.SessionID, "error", err)
				return
			}
		}
	}
}

func uplinkLoop(logger *slog.Logger, s *session.Session) {
	ctx := s.Pipelines.Lifecycle.Ctx
	for {
		select {
		case <-ctx.Done():
			return
		case frame := <-s.Pipelines.Uplink.BrowserPCMIn:
			// TODO: encode PCM -> negotiated RTP payload and packetize.
			if s.Media.RTPSocket != nil && s.Media.RemoteRTP.Port > 0 {
				remoteIP := net.ParseIP(s.Media.RemoteRTP.IP)
				if remoteIP != nil {
					_, err := s.Media.RTPSocket.WriteToUDP(frame, &net.UDPAddr{
						IP:   remoteIP,
						Port: s.Media.RemoteRTP.Port,
					})
					if err != nil {
						logger.Warn("rtp send failed", "session_id", s.SessionID, "error", err)
					}
				}
			}

			// Local loopback keeps FE testable until SIP/RTP bridge is wired.
			enqueueDropOldest(s.Pipelines.Downlink.InboundRTP, frame)
		}
	}
}

func downlinkLoop(logger *slog.Logger, s *session.Session) {
	ctx := s.Pipelines.Lifecycle.Ctx
	for {
		select {
		case <-ctx.Done():
			return
		case payload := <-s.Pipelines.Downlink.InboundRTP:
			// TODO: depacketize and decode RTP payload -> PCM16.
			enqueueDropOldest(s.Pipelines.Downlink.BrowserPCMOut, payload)
		}
	}
}

func rtpReadLoop(logger *slog.Logger, s *session.Session) {
	ctx := s.Pipelines.Lifecycle.Ctx
	buf := make([]byte, 2048)
	for {
		_ = s.Media.RTPSocket.SetReadDeadline(time.Now().Add(500 * time.Millisecond))
		n, _, err := s.Media.RTPSocket.ReadFromUDP(buf)
		if err != nil {
			if ne, ok := err.(net.Error); ok && ne.Timeout() {
				select {
				case <-ctx.Done():
					return
				default:
					continue
				}
			}
			if errors.Is(err, net.ErrClosed) {
				return
			}
			logger.Warn("rtp read failed", "session_id", s.SessionID, "error", err)
			continue
		}
		payload := append([]byte(nil), buf[:n]...)
		enqueueDropOldest(s.Pipelines.Downlink.InboundRTP, payload)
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
		// Fallback to wildcard bind if the requested IP is not bindable on this host.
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

func enqueueSignal(ch chan []byte, message any) {
	data, err := json.Marshal(message)
	if err != nil {
		return
	}
	select {
	case ch <- data:
	default:
		// Signaling should normally be lossless. If the queue is saturated, drop newest to avoid deadlock.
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

func generateCallID(sessionID string) string {
	short := sessionID
	if len(short) > 8 {
		short = short[:8]
	}
	return fmt.Sprintf("%d-%s", time.Now().UnixNano(), short)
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
