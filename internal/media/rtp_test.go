package media

import (
	"testing"
)

func TestRTPPipelinePacketizeDepacketize(t *testing.T) {
	p := NewRTPPipeline("127.0.0.1", 9000, 0)
	startSeq := p.Sequence
	startTS := p.Timestamp
	payload := []byte{0x01, 0x02, 0x03, 0x04}

	raw, err := p.Packetize(payload)
	if err != nil {
		t.Fatalf("Packetize() error = %v", err)
	}

	got, err := p.Depacketize(raw)
	if err != nil {
		t.Fatalf("Depacketize() error = %v", err)
	}

	if got.Header.Version != 2 {
		t.Fatalf("RTP version = %d, want 2", got.Header.Version)
	}
	if got.Header.PayloadType != 0 {
		t.Fatalf("PayloadType = %d, want 0", got.Header.PayloadType)
	}
	if got.Header.SequenceNumber != startSeq {
		t.Fatalf("SequenceNumber = %d, want %d", got.Header.SequenceNumber, startSeq)
	}
	if got.Header.Timestamp != startTS {
		t.Fatalf("Timestamp = %d, want %d", got.Header.Timestamp, startTS)
	}
	if string(got.Payload) != string(payload) {
		t.Fatalf("Payload = %v, want %v", got.Payload, payload)
	}

	if p.Sequence != startSeq+1 {
		t.Fatalf("pipeline sequence after packetize = %d, want %d", p.Sequence, startSeq+1)
	}
	if p.Timestamp != startTS+p.SamplesPerPkt {
		t.Fatalf("pipeline timestamp after packetize = %d, want %d", p.Timestamp, startTS+p.SamplesPerPkt)
	}
}

func TestRTPPipelineSetRemote(t *testing.T) {
	p := NewRTPPipeline("127.0.0.1", 9000, 8)
	p.SetRemote("10.0.0.10", 16384)

	if p.RemoteIP != "10.0.0.10" {
		t.Fatalf("RemoteIP = %s, want %s", p.RemoteIP, "10.0.0.10")
	}
	if p.RemotePort != 16384 {
		t.Fatalf("RemotePort = %d, want %d", p.RemotePort, 16384)
	}
}

func TestRTPPipelineDepacketizeRejectsInvalidVersion(t *testing.T) {
	raw := []byte{
		0x40,       // version=1 (invalid), payload type in low bits of next byte
		0x00,       // marker/payload
		0x00, 0x01, // seq
		0x00, 0x00, 0x00, 0x01, // ts
		0x00, 0x00, 0x00, 0x01, // ssrc
	}
	p := NewRTPPipeline("127.0.0.1", 9000, 0)
	if _, err := p.Depacketize(raw); err == nil {
		t.Fatal("Depacketize() expected invalid rtp version error")
	}
}

func TestPeekRTPHeader(t *testing.T) {
	p := NewRTPPipeline("127.0.0.1", 9000, 0)
	raw, err := p.Packetize([]byte{0xAA, 0xBB})
	if err != nil {
		t.Fatalf("Packetize() error = %v", err)
	}

	h, err := PeekRTPHeader(raw)
	if err != nil {
		t.Fatalf("PeekRTPHeader() error = %v", err)
	}
	if h.Version != 2 {
		t.Fatalf("Version = %d, want 2", h.Version)
	}
	if h.PayloadType != 0 {
		t.Fatalf("PayloadType = %d, want 0", h.PayloadType)
	}
}

func TestPeekRTPHeaderTooShort(t *testing.T) {
	if _, err := PeekRTPHeader([]byte{0x01, 0x02}); err == nil {
		t.Fatal("PeekRTPHeader() expected error for short packet")
	}
}

func TestGuessSSRC(t *testing.T) {
	p := NewRTPPipeline("127.0.0.1", 9000, 0)
	raw, err := p.Packetize([]byte{0xAA})
	if err != nil {
		t.Fatalf("Packetize() error = %v", err)
	}
	ssrc := GuessSSRC(raw)
	if ssrc != p.SSRC {
		t.Fatalf("GuessSSRC() = %d, want %d", ssrc, p.SSRC)
	}
	if GuessSSRC([]byte{0x00}) != 0 {
		t.Fatal("GuessSSRC() for short packet should return 0")
	}
}
