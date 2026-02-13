package web

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"testing"
	"time"

	"voice-client-go/internal/session"
)

func validConfig() session.SessionConfig {
	return session.SessionConfig{
		SIP: session.SIPConfig{
			ServerIP:   "208.69.29.54",
			ServerPort: 0,
			Transport:  "",
			LocalIP:    "",
			FromNumber: "+15551234567",
		},
		TLS: session.TLSConfig{
			UseMTLS: false,
		},
		Media: session.MediaConfig{
			Codecs:          []string{"pcmu", "pcma"},
			PtimeMS:         0,
			SRTPMode:        "",
			DTMFPayloadType: 0,
			LocalIP:         "",
		},
	}
}

func genTestCertPEM(t *testing.T) (certPEM string, keyPEM string) {
	t.Helper()

	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatalf("rsa.GenerateKey() error = %v", err)
	}

	serial, err := rand.Int(rand.Reader, big.NewInt(1<<62))
	if err != nil {
		t.Fatalf("rand.Int() error = %v", err)
	}

	template := &x509.Certificate{
		SerialNumber: serial,
		Subject: pkix.Name{
			CommonName: "voice-client-go-test",
		},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth, x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("x509.CreateCertificate() error = %v", err)
	}

	certBlock := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyBlock := pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(key)})
	return string(certBlock), string(keyBlock)
}

func TestValidateConnectMessage(t *testing.T) {
	ok := incomingMessage{
		Type:      "connect",
		SessionID: "550e8400-e29b-41d4-a716-446655440000",
	}
	if err := validateConnectMessage(ok); err != nil {
		t.Fatalf("validateConnectMessage(valid) error = %v", err)
	}

	if err := validateConnectMessage(incomingMessage{Type: "call"}); err == nil {
		t.Fatal("validateConnectMessage(non-connect) expected error")
	}
	if err := validateConnectMessage(incomingMessage{
		Type:      "connect",
		SessionID: "not-a-uuid",
	}); err == nil {
		t.Fatal("validateConnectMessage(invalid uuid) expected error")
	}
}

func TestNormalizeConfigDefaults(t *testing.T) {
	cfg := validConfig()
	if err := normalizeConfig(&cfg); err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}

	if cfg.SIP.Transport != "tls" {
		t.Fatalf("SIP.Transport = %q, want tls", cfg.SIP.Transport)
	}
	if cfg.SIP.ServerPort != 5061 {
		t.Fatalf("SIP.ServerPort = %d, want 5061", cfg.SIP.ServerPort)
	}
	if cfg.Media.PtimeMS != 20 {
		t.Fatalf("Media.PtimeMS = %d, want 20", cfg.Media.PtimeMS)
	}
	if cfg.Media.DTMFPayloadType != 101 {
		t.Fatalf("Media.DTMFPayloadType = %d, want 101", cfg.Media.DTMFPayloadType)
	}
	if cfg.Media.SRTPMode != "mandatory" {
		t.Fatalf("Media.SRTPMode = %q, want mandatory", cfg.Media.SRTPMode)
	}
	if cfg.SIP.LocalIP != "127.0.0.1" {
		t.Fatalf("SIP.LocalIP = %q, want 127.0.0.1", cfg.SIP.LocalIP)
	}
	if cfg.Media.LocalIP != "127.0.0.1" {
		t.Fatalf("Media.LocalIP = %q, want 127.0.0.1", cfg.Media.LocalIP)
	}
}

func TestNormalizeConfigUDPDefaults(t *testing.T) {
	cfg := validConfig()
	cfg.SIP.Transport = "udp"
	cfg.SIP.ServerPort = 0
	cfg.Media.SRTPMode = "disabled"

	if err := normalizeConfig(&cfg); err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if cfg.SIP.ServerPort != 5060 {
		t.Fatalf("SIP.ServerPort = %d, want 5060", cfg.SIP.ServerPort)
	}
}

func TestNormalizeConfigValidationFailures(t *testing.T) {
	tests := []struct {
		name string
		cfg  func() session.SessionConfig
	}{
		{
			name: "invalid transport",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.SIP.Transport = "tcp"
				return c
			},
		},
		{
			name: "missing server ip",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.SIP.ServerIP = ""
				return c
			},
		},
		{
			name: "invalid from number",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.SIP.FromNumber = "5551234567"
				return c
			},
		},
		{
			name: "invalid ptime",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.Media.PtimeMS = 30
				return c
			},
		},
		{
			name: "invalid dtmf payload",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.Media.DTMFPayloadType = 111
				return c
			},
		},
		{
			name: "invalid srtp mode",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.Media.SRTPMode = "optional"
				return c
			},
		},
		{
			name: "invalid codec",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.Media.Codecs = []string{"pcmu", "opus"}
				return c
			},
		},
		{
			name: "mtls missing fields",
			cfg: func() session.SessionConfig {
				c := validConfig()
				c.TLS.UseMTLS = true
				return c
			},
		},
	}

	for _, tc := range tests {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			cfg := tc.cfg()
			if err := normalizeConfig(&cfg); err == nil {
				t.Fatal("normalizeConfig() expected error")
			}
		})
	}
}

func TestNormalizeConfigCodecDedup(t *testing.T) {
	cfg := validConfig()
	cfg.Media.Codecs = []string{"pcmu", "pcma", "pcmu", "pcma"}
	if err := normalizeConfig(&cfg); err != nil {
		t.Fatalf("normalizeConfig() error = %v", err)
	}
	if len(cfg.Media.Codecs) != 2 {
		t.Fatalf("expected 2 deduped codecs, got %d (%v)", len(cfg.Media.Codecs), cfg.Media.Codecs)
	}
	if cfg.Media.Codecs[0] != "pcmu" || cfg.Media.Codecs[1] != "pcma" {
		t.Fatalf("unexpected codec order/content: %v", cfg.Media.Codecs)
	}
}

func TestBuildSIPTLSConfig(t *testing.T) {
	cfg := validConfig()
	cfg.SIP.Transport = "udp"
	tlsCfg, err := buildSIPTLSConfig(cfg)
	if err != nil {
		t.Fatalf("buildSIPTLSConfig(udp) error = %v", err)
	}
	if tlsCfg != nil {
		t.Fatal("buildSIPTLSConfig(udp) expected nil config")
	}

	cfg = validConfig()
	cfg.SIP.Transport = "tls"
	cfg.SIP.ServerIP = "sip.example.com"
	tlsCfg, err = buildSIPTLSConfig(cfg)
	if err != nil {
		t.Fatalf("buildSIPTLSConfig(tls) error = %v", err)
	}
	if tlsCfg == nil {
		t.Fatal("buildSIPTLSConfig(tls) returned nil")
	}
	if tlsCfg.ServerName != "sip.example.com" {
		t.Fatalf("ServerName = %q, want %q", tlsCfg.ServerName, "sip.example.com")
	}
	if tlsCfg.MinVersion != tls.VersionTLS12 || tlsCfg.MaxVersion != tls.VersionTLS12 {
		t.Fatalf("unexpected TLS version bounds: min=%d max=%d", tlsCfg.MinVersion, tlsCfg.MaxVersion)
	}
}

func TestBuildSIPTLSConfigWithMTLSAndCA(t *testing.T) {
	certPEM, keyPEM := genTestCertPEM(t)

	cfg := validConfig()
	cfg.SIP.Transport = "tls"
	cfg.TLS.UseMTLS = true
	cfg.TLS.CACertPEM = certPEM
	cfg.TLS.ClientCertPEM = certPEM
	cfg.TLS.ClientKeyPEM = keyPEM

	tlsCfg, err := buildSIPTLSConfig(cfg)
	if err != nil {
		t.Fatalf("buildSIPTLSConfig() error = %v", err)
	}
	if tlsCfg == nil {
		t.Fatal("buildSIPTLSConfig() returned nil")
	}
	if len(tlsCfg.Certificates) != 1 {
		t.Fatalf("Certificates len = %d, want 1", len(tlsCfg.Certificates))
	}
	if tlsCfg.RootCAs == nil {
		t.Fatal("RootCAs expected when CA PEM is provided")
	}
}

func TestBuildSIPTLSConfigErrors(t *testing.T) {
	cfg := validConfig()
	cfg.SIP.Transport = "tls"
	cfg.TLS.CACertPEM = "not a pem"
	if _, err := buildSIPTLSConfig(cfg); err == nil {
		t.Fatal("buildSIPTLSConfig() expected bad CA PEM error")
	}

	cfg = validConfig()
	cfg.SIP.Transport = "tls"
	cfg.TLS.UseMTLS = true
	cfg.TLS.ClientCertPEM = "bad cert"
	cfg.TLS.ClientKeyPEM = "bad key"
	if _, err := buildSIPTLSConfig(cfg); err == nil {
		t.Fatal("buildSIPTLSConfig() expected invalid key pair error")
	}
}
