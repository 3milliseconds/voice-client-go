package session

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sync"
	"time"

	"voice-client-go/internal/media"
	"voice-client-go/internal/sip"
)

type SessionConfig struct {
	SIP   SIPConfig   `json:"sip"`
	TLS   TLSConfig   `json:"tls"`
	Media MediaConfig `json:"media"`
}

type SIPConfig struct {
	ServerIP   string `json:"server_ip"`
	ServerPort int    `json:"server_port"`
	Transport  string `json:"transport"`
	LocalIP    string `json:"local_ip"`
	FromNumber string `json:"from_number"`
}

type TLSConfig struct {
	UseMTLS       bool   `json:"use_mtls"`
	CACertPEM     string `json:"ca_cert_pem"`
	ClientCertPEM string `json:"client_cert_pem"`
	ClientKeyPEM  string `json:"client_key_pem"`
}

type MediaConfig struct {
	Codecs          []string `json:"codecs"`
	PtimeMS         int      `json:"ptime_ms"`
	SRTPMode        string   `json:"srtp_mode"`
	DTMFPayloadType int      `json:"dtmf_payload_type"`
	LocalIP         string   `json:"local_ip"`
}

type BrowserEndpoint struct {
	RemoteAddr string
	RemoteIP   string
	RemotePort int
	WS         any // placeholder for websocket connection
}

type RTPEndpoint struct {
	IP   string
	Port int
}

type SIPState struct {
	Client *sip.Client
	Dialog *sip.Dialog
	CallID string
}

type MediaState struct {
	LocalRTP        RTPEndpoint
	RemoteRTP       RTPEndpoint
	RTPSocket       *net.UDPConn
	Codec           media.Codec
	PayloadType     uint8
	DTMFPayloadType uint8
	SRTPEnabled     bool
	LocalSDES       *media.SDESKeys
	Encoder         media.Encoder
	Decoder         media.Decoder
	RTP             *media.RTPPipeline
	SRTP            *media.SRTPPipeline
}

type SessionPipelines struct {
	Lifecycle media.Lifecycle
	Uplink    *media.UplinkPipeline
	Downlink  *media.DownlinkPipeline
	SignalOut chan []byte
}

type Session struct {
	SessionID string
	Config    SessionConfig
	Browser   BrowserEndpoint
	SIP       SIPState
	Media     MediaState
	Pipelines SessionPipelines
	CallState string
	Reason    string
	Muted     bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

type Manager struct {
	mu              sync.RWMutex
	sessions        map[string]*Session // session_id -> session
	callIDToSession map[string]string   // SIP Call-ID -> session_id
}

func NewManager() *Manager {
	return &Manager{
		sessions:        make(map[string]*Session),
		callIDToSession: make(map[string]string),
	}
}

func (m *Manager) Create(sessionID string, cfg SessionConfig, browser BrowserEndpoint) (*Session, error) {
	if sessionID == "" {
		return nil, errors.New("session_id is required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.sessions[sessionID]; exists {
		return nil, fmt.Errorf("session %q already exists", sessionID)
	}

	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	s := &Session{
		SessionID: sessionID,
		Config:    cfg,
		Browser:   browser,
		CallState: "idle",
		Pipelines: SessionPipelines{
			Lifecycle: media.NewLifecycle(ctx, cancel),
			Uplink:    media.NewUplinkPipeline(),
			Downlink:  media.NewDownlinkPipeline(),
			SignalOut: make(chan []byte, 32),
		},
		CreatedAt: now,
		UpdatedAt: now,
	}

	// TODO: initialize SIP transport/client and media pipelines from cfg.
	m.sessions[sessionID] = s
	return s, nil
}

func (m *Manager) Get(sessionID string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	s, ok := m.sessions[sessionID]
	return s, ok
}

func (m *Manager) Update(sessionID string, fn func(*Session)) bool {
	m.mu.Lock()
	defer m.mu.Unlock()

	s, ok := m.sessions[sessionID]
	if !ok {
		return false
	}
	fn(s)
	s.UpdatedAt = time.Now().UTC()
	return true
}

func (m *Manager) SetCallState(sessionID, state, reason string) bool {
	return m.Update(sessionID, func(s *Session) {
		s.CallState = state
		s.Reason = reason
	})
}

func (m *Manager) SetMuted(sessionID string, muted bool) bool {
	return m.Update(sessionID, func(s *Session) {
		s.Muted = muted
	})
}

func (m *Manager) SetLocalRTP(sessionID string, endpoint RTPEndpoint, sock *net.UDPConn) bool {
	return m.Update(sessionID, func(s *Session) {
		s.Media.LocalRTP = endpoint
		s.Media.RTPSocket = sock
	})
}

func (m *Manager) SetRemoteRTP(sessionID string, endpoint RTPEndpoint) bool {
	return m.Update(sessionID, func(s *Session) {
		s.Media.RemoteRTP = endpoint
	})
}

func (m *Manager) SetSIPClient(sessionID string, client *sip.Client) bool {
	return m.Update(sessionID, func(s *Session) {
		s.SIP.Client = client
	})
}

func (m *Manager) SetMediaStack(
	sessionID string,
	codec media.Codec,
	payloadType uint8,
	dtmfPayloadType uint8,
	encoder media.Encoder,
	decoder media.Decoder,
	rtp *media.RTPPipeline,
) bool {
	return m.Update(sessionID, func(s *Session) {
		s.Media.Codec = codec
		s.Media.PayloadType = payloadType
		s.Media.DTMFPayloadType = dtmfPayloadType
		s.Media.Encoder = encoder
		s.Media.Decoder = decoder
		s.Media.RTP = rtp
	})
}

func (m *Manager) SetSRTP(
	sessionID string,
	enabled bool,
	localKeys *media.SDESKeys,
	srtp *media.SRTPPipeline,
) bool {
	return m.Update(sessionID, func(s *Session) {
		s.Media.SRTPEnabled = enabled
		s.Media.LocalSDES = localKeys
		s.Media.SRTP = srtp
	})
}

func (m *Manager) SetCallID(sessionID, callID string) bool {
	return m.Update(sessionID, func(s *Session) {
		s.SIP.CallID = callID
	})
}

func (m *Manager) Snapshot(sessionID string) (Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	s, ok := m.sessions[sessionID]
	if !ok {
		return Session{}, false
	}
	return *s, true
}

func (m *Manager) BindCallID(sessionID, callID string) error {
	if sessionID == "" || callID == "" {
		return errors.New("session_id and call_id are required")
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	if _, exists := m.sessions[sessionID]; !exists {
		return fmt.Errorf("session %q not found", sessionID)
	}
	m.callIDToSession[callID] = sessionID
	return nil
}

func (m *Manager) ResolveByCallID(callID string) (*Session, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()

	sessionID, ok := m.callIDToSession[callID]
	if !ok {
		return nil, false
	}
	s, ok := m.sessions[sessionID]
	return s, ok
}

func (m *Manager) Delete(sessionID string) {
	m.mu.Lock()
	s, ok := m.sessions[sessionID]
	if ok {
		if s.Media.RTPSocket != nil {
			_ = s.Media.RTPSocket.Close()
		}
		if s.SIP.Client != nil {
			_ = s.SIP.Client.Stop()
		}
		delete(m.sessions, sessionID)
		for callID, sid := range m.callIDToSession {
			if sid == sessionID {
				delete(m.callIDToSession, callID)
			}
		}
	}
	m.mu.Unlock()

	if ok && s.Pipelines.Lifecycle.Cancel != nil {
		s.Pipelines.Lifecycle.Cancel()
	}
}
