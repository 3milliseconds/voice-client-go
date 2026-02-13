package media

import (
	"encoding/binary"
	"testing"
)

func pcmFrameFromSamples(samples []int16) []byte {
	out := make([]byte, len(samples)*2)
	for i, sample := range samples {
		binary.LittleEndian.PutUint16(out[i*2:], uint16(sample))
	}
	return out
}

func sampleFromPCM(frame []byte, idx int) int16 {
	return int16(binary.LittleEndian.Uint16(frame[idx*2:]))
}

func TestParseCodec(t *testing.T) {
	tests := []struct {
		name    string
		input   string
		want    Codec
		wantErr bool
	}{
		{name: "pcmu", input: "pcmu", want: CodecPCMU},
		{name: "pcma", input: "pcma", want: CodecPCMA},
		{name: "invalid", input: "opus", wantErr: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseCodec(tc.input)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ParseCodec() error = %v, wantErr %v", err, tc.wantErr)
			}
			if got != tc.want {
				t.Fatalf("ParseCodec() = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPayloadTypeForCodec(t *testing.T) {
	tests := []struct {
		codec   Codec
		wantPT  uint8
		wantErr bool
	}{
		{codec: CodecPCMU, wantPT: 0},
		{codec: CodecPCMA, wantPT: 8},
		{codec: Codec("bad"), wantErr: true},
	}

	for _, tc := range tests {
		got, err := PayloadTypeForCodec(tc.codec)
		if (err != nil) != tc.wantErr {
			t.Fatalf("PayloadTypeForCodec(%q) error = %v, wantErr %v", tc.codec, err, tc.wantErr)
		}
		if got != tc.wantPT {
			t.Fatalf("PayloadTypeForCodec(%q) = %d, want %d", tc.codec, got, tc.wantPT)
		}
	}
}

func TestNewG711Codec(t *testing.T) {
	if _, err := NewG711Codec(CodecPCMU); err != nil {
		t.Fatalf("NewG711Codec(PCMU) error = %v", err)
	}
	if _, err := NewG711Codec(CodecPCMA); err != nil {
		t.Fatalf("NewG711Codec(PCMA) error = %v", err)
	}
	if _, err := NewG711Codec("opus"); err == nil {
		t.Fatal("NewG711Codec(opus) expected error")
	}
}

func TestG711CodecEncodeRejectsOddPCM(t *testing.T) {
	codec, err := NewG711Codec(CodecPCMU)
	if err != nil {
		t.Fatalf("NewG711Codec error = %v", err)
	}

	if _, err := codec.EncodePCM([]byte{0x01}); err == nil {
		t.Fatal("EncodePCM expected error for odd byte-length frame")
	}
}

func TestG711CodecKnownVectors(t *testing.T) {
	type vector struct {
		inSample int16
		enc      byte
		dec      int16
	}

	tests := []struct {
		name    string
		codec   Codec
		vectors []vector
	}{
		{
			name:  "pcmu",
			codec: CodecPCMU,
			vectors: []vector{
				{inSample: -32768, enc: 112, dec: -120},
				{inSample: -20000, enc: 118, dec: -72},
				{inSample: -12345, enc: 121, dec: -48},
				{inSample: -1, enc: 77, dec: -1052},
				{inSample: 0, enc: 205, dec: 1052},
				{inSample: 1, enc: 205, dec: 1052},
				{inSample: 12345, enc: 121, dec: -48},
				{inSample: 20000, enc: 118, dec: -72},
				{inSample: 32767, enc: 112, dec: -120},
			},
		},
		{
			name:  "pcma",
			codec: CodecPCMA,
			vectors: []vector{
				{inSample: -32768, enc: 218, dec: 248},
				{inSample: -20000, enc: 220, dec: 152},
				{inSample: -12345, enc: 201, dec: 456},
				{inSample: -1, enc: 165, dec: 16896},
				{inSample: 0, enc: 37, dec: -16896},
				{inSample: 1, enc: 37, dec: -16896},
				{inSample: 12345, enc: 73, dec: -456},
				{inSample: 20000, enc: 92, dec: -152},
				{inSample: 32767, enc: 90, dec: -248},
			},
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			codec, err := NewG711Codec(tc.codec)
			if err != nil {
				t.Fatalf("NewG711Codec(%q) error = %v", tc.codec, err)
			}

			for i, v := range tc.vectors {
				frame := pcmFrameFromSamples([]int16{v.inSample})
				enc, err := codec.EncodePCM(frame)
				if err != nil {
					t.Fatalf("EncodePCM[%d] error = %v", i, err)
				}
				if len(enc) != 1 {
					t.Fatalf("EncodePCM[%d] len = %d, want 1", i, len(enc))
				}
				if enc[0] != v.enc {
					t.Fatalf("EncodePCM[%d] byte = %d, want %d", i, enc[0], v.enc)
				}

				dec, err := codec.DecodeToPCM(enc)
				if err != nil {
					t.Fatalf("DecodeToPCM[%d] error = %v", i, err)
				}
				if len(dec) != 2 {
					t.Fatalf("DecodeToPCM[%d] len = %d, want 2", i, len(dec))
				}
				gotSample := sampleFromPCM(dec, 0)
				if gotSample != v.dec {
					t.Fatalf("DecodeToPCM[%d] sample = %d, want %d", i, gotSample, v.dec)
				}
			}
		})
	}
}

func TestG711CodecFrameLengths(t *testing.T) {
	samples := make([]int16, 160)
	for i := range samples {
		samples[i] = int16((i * 233) - 16000)
	}
	input := pcmFrameFromSamples(samples)

	for _, c := range []Codec{CodecPCMU, CodecPCMA} {
		codec, err := NewG711Codec(c)
		if err != nil {
			t.Fatalf("NewG711Codec(%q) error = %v", c, err)
		}

		encoded, err := codec.EncodePCM(input)
		if err != nil {
			t.Fatalf("EncodePCM(%q) error = %v", c, err)
		}
		if len(encoded) != len(samples) {
			t.Fatalf("EncodePCM(%q) len = %d, want %d", c, len(encoded), len(samples))
		}

		decoded, err := codec.DecodeToPCM(encoded)
		if err != nil {
			t.Fatalf("DecodeToPCM(%q) error = %v", c, err)
		}
		if len(decoded) != len(input) {
			t.Fatalf("DecodeToPCM(%q) len = %d, want %d", c, len(decoded), len(input))
		}
	}
}
