package sip

import (
	"fmt"
	"strings"
	"testing"

	"voice-client-go/internal/media"
)

func TestBuildOfferMandatorySRTP(t *testing.T) {
	sdp, keys, err := BuildOffer("127.0.0.1", 40000, []media.Codec{media.CodecPCMU}, "mandatory")
	if err != nil {
		t.Fatalf("BuildOffer() error = %v", err)
	}
	if keys == nil {
		t.Fatal("BuildOffer() expected SDES keys for mandatory SRTP")
	}
	if keys.CryptoSuite != "AES_CM_128_HMAC_SHA1_80" {
		t.Fatalf("CryptoSuite = %q, want AES_CM_128_HMAC_SHA1_80", keys.CryptoSuite)
	}

	wantContains := []string{
		"m=audio 40000 RTP/SAVP 0 101",
		"a=rtpmap:0 PCMU/8000",
		"a=rtpmap:101 telephone-event/8000",
		"a=fmtp:101 0-15",
		"a=ptime:20",
		"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:",
	}
	for _, s := range wantContains {
		if !strings.Contains(sdp, s) {
			t.Fatalf("SDP missing expected fragment %q\nSDP:\n%s", s, sdp)
		}
	}
}

func TestBuildOfferDisabledSRTP(t *testing.T) {
	sdp, keys, err := BuildOffer("127.0.0.1", 40002, []media.Codec{media.CodecPCMA}, "disabled")
	if err != nil {
		t.Fatalf("BuildOffer() error = %v", err)
	}
	if keys != nil {
		t.Fatal("BuildOffer() expected nil SDES keys for disabled SRTP")
	}
	if strings.Contains(sdp, "a=crypto:") {
		t.Fatalf("SDP should not contain crypto attributes in disabled mode:\n%s", sdp)
	}
	if !strings.Contains(sdp, "m=audio 40002 RTP/AVP 8 101") {
		t.Fatalf("SDP missing expected media line:\n%s", sdp)
	}
	if !strings.Contains(sdp, "a=rtpmap:8 PCMA/8000") {
		t.Fatalf("SDP missing expected PCMA line:\n%s", sdp)
	}
}

func TestBuildOfferInvalidCodec(t *testing.T) {
	if _, _, err := BuildOffer("127.0.0.1", 40000, []media.Codec{media.Codec("opus")}, "mandatory"); err == nil {
		t.Fatal("BuildOffer() expected unsupported codec error")
	}
	if _, _, err := BuildOffer("127.0.0.1", 40000, nil, "mandatory"); err == nil {
		t.Fatal("BuildOffer() expected error for empty codec list")
	}
}

func TestParseAnswer(t *testing.T) {
	raw := strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 203.0.113.10",
		"s=-",
		"c=IN IP4 203.0.113.10",
		"t=0 0",
		"m=audio 40120 RTP/SAVP 8 101",
		"a=rtpmap:8 PCMA/8000",
		"a=rtpmap:101 telephone-event/8000",
		"a=fmtp:101 0-15",
		"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:AQIDBAUGBwgJCgsMDQ4PEBESExQVFhcYGRobHB0e",
	}, "\r\n") + "\r\n"

	got, err := ParseAnswer([]byte(raw))
	if err != nil {
		t.Fatalf("ParseAnswer() error = %v", err)
	}

	if got.RemoteIP != "203.0.113.10" {
		t.Fatalf("RemoteIP = %q, want %q", got.RemoteIP, "203.0.113.10")
	}
	if got.RemotePort != 40120 {
		t.Fatalf("RemotePort = %d, want %d", got.RemotePort, 40120)
	}
	if got.Codec != media.CodecPCMA {
		t.Fatalf("Codec = %q, want %q", got.Codec, media.CodecPCMA)
	}
	if got.PayloadType != 8 {
		t.Fatalf("PayloadType = %d, want %d", got.PayloadType, 8)
	}
	if got.DTMFPayloadType != 101 {
		t.Fatalf("DTMFPayloadType = %d, want %d", got.DTMFPayloadType, 101)
	}
	if got.RemoteSDES == nil {
		t.Fatal("RemoteSDES expected to be parsed")
	}
	if got.RemoteSDES.CryptoSuite != "AES_CM_128_HMAC_SHA1_80" {
		t.Fatalf("RemoteSDES.CryptoSuite = %q", got.RemoteSDES.CryptoSuite)
	}
	if len(got.RemoteSDES.MasterKey) != 16 || len(got.RemoteSDES.MasterSalt) != 14 {
		t.Fatalf("unexpected SDES key sizes: key=%d salt=%d", len(got.RemoteSDES.MasterKey), len(got.RemoteSDES.MasterSalt))
	}
}

func TestParseAnswerMissingEndpoint(t *testing.T) {
	raw := strings.Join([]string{
		"v=0",
		"o=- 0 0 IN IP4 203.0.113.10",
		"s=-",
		"t=0 0",
		"m=audio 0 RTP/AVP 0",
	}, "\r\n") + "\r\n"

	if _, err := ParseAnswer([]byte(raw)); err == nil {
		t.Fatal("ParseAnswer() expected missing endpoint error")
	}
}

func TestParseRemoteSDESErrors(t *testing.T) {
	tests := []string{
		"a=crypto:",
		"a=crypto:1 AES_CM_128_HMAC_SHA1_80",
		"a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:not_base64",
	}
	for _, tc := range tests {
		tc := tc
		t.Run(fmt.Sprintf("line=%q", tc), func(t *testing.T) {
			if _, err := parseRemoteSDES(tc); err == nil {
				t.Fatal("parseRemoteSDES() expected error")
			}
		})
	}
}
