package media

import (
	"encoding/base64"
	"testing"
)

func testSDESKeys(suite string) SDESKeys {
	return SDESKeys{
		CryptoSuite: suite,
		MasterKey: []byte{
			0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
			0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x10,
		},
		MasterSalt: []byte{
			0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17,
			0x18, 0x19, 0x1A, 0x1B, 0x1C, 0x1D, 0x1E,
		},
	}
}

func TestParseInlineKey(t *testing.T) {
	input := append([]byte{
		0x01, 0x02, 0x03, 0x04, 0x05, 0x06, 0x07, 0x08,
		0x09, 0x0A, 0x0B, 0x0C, 0x0D, 0x0E, 0x0F, 0x10,
	}, []byte{
		0x11, 0x12, 0x13, 0x14, 0x15, 0x16, 0x17,
		0x18, 0x19, 0x1A, 0x1B, 0x1C, 0x1D, 0x1E,
	}...)
	inline := base64.StdEncoding.EncodeToString(input)

	key, salt, err := ParseInlineKey(inline)
	if err != nil {
		t.Fatalf("ParseInlineKey() error = %v", err)
	}
	if len(key) != 16 {
		t.Fatalf("key len = %d, want 16", len(key))
	}
	if len(salt) != 14 {
		t.Fatalf("salt len = %d, want 14", len(salt))
	}
	for i := range input[:16] {
		if key[i] != input[i] {
			t.Fatalf("key[%d] = %d, want %d", i, key[i], input[i])
		}
	}
	for i := range input[16:30] {
		if salt[i] != input[i+16] {
			t.Fatalf("salt[%d] = %d, want %d", i, salt[i], input[i+16])
		}
	}
}

func TestParseInlineKeyErrors(t *testing.T) {
	if _, _, err := ParseInlineKey("not-base64"); err == nil {
		t.Fatal("ParseInlineKey() expected base64 parse error")
	}

	short := base64.StdEncoding.EncodeToString([]byte{0x01, 0x02, 0x03})
	if _, _, err := ParseInlineKey(short); err == nil {
		t.Fatal("ParseInlineKey() expected short-key error")
	}
}

func TestProfileFromSDES(t *testing.T) {
	if _, err := profileFromSDES(sdesProfile80); err != nil {
		t.Fatalf("profileFromSDES(%q) error = %v", sdesProfile80, err)
	}
	if _, err := profileFromSDES(sdesProfile32); err != nil {
		t.Fatalf("profileFromSDES(%q) error = %v", sdesProfile32, err)
	}
	if _, err := profileFromSDES("UNKNOWN_SUITE"); err == nil {
		t.Fatal("profileFromSDES() expected unsupported suite error")
	}
}

func TestNewSRTPPipelineRoundTrip(t *testing.T) {
	keys := testSDESKeys(sdesProfile80)
	p, err := NewSRTPPipeline(keys, keys)
	if err != nil {
		t.Fatalf("NewSRTPPipeline() error = %v", err)
	}
	if !p.Enabled {
		t.Fatal("SRTP pipeline should be enabled")
	}
	if p.Send == nil || p.Recv == nil {
		t.Fatal("SRTP pipeline contexts should be initialized")
	}

	rtpPipe := NewRTPPipeline("127.0.0.1", 9000, 0)
	raw, err := rtpPipe.Packetize([]byte{0xAA, 0xBB, 0xCC, 0xDD})
	if err != nil {
		t.Fatalf("Packetize() error = %v", err)
	}
	h, err := PeekRTPHeader(raw)
	if err != nil {
		t.Fatalf("PeekRTPHeader() error = %v", err)
	}

	enc, err := p.Send.EncryptRTP(nil, raw, &h)
	if err != nil {
		t.Fatalf("EncryptRTP() error = %v", err)
	}

	dec, err := p.Recv.DecryptRTP(nil, enc, &h)
	if err != nil {
		t.Fatalf("DecryptRTP() error = %v", err)
	}
	if string(dec) != string(raw) {
		t.Fatalf("decrypted packet mismatch: got %v want %v", dec, raw)
	}
}

func TestNewSRTPPipelineMissingKeys(t *testing.T) {
	_, err := NewSRTPPipeline(SDESKeys{}, SDESKeys{})
	if err == nil {
		t.Fatal("NewSRTPPipeline() expected missing key material error")
	}
}
