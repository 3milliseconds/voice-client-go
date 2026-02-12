package media

import (
	"errors"
)

// Codec is a placeholder type for media codec selection.
type Codec string

const (
	CodecPCMU Codec = "pcmu"
	CodecPCMA Codec = "pcma"
)

// Encoder converts browser PCM16 frames to RTP payload codec bytes.
type Encoder interface {
	EncodePCM(frame []byte) ([]byte, error)
}

// Decoder converts RTP payload codec bytes into browser PCM16 frames.
type Decoder interface {
	DecodeToPCM(payload []byte) ([]byte, error)
}

type G711Codec struct {
	codec Codec
}

func NewG711Codec(codec Codec) (*G711Codec, error) {
	switch codec {
	case CodecPCMU, CodecPCMA:
		return &G711Codec{codec: codec}, nil
	default:
		return nil, errors.New("unsupported codec")
	}
}

func (c *G711Codec) EncodePCM(frame []byte) ([]byte, error) {
	if len(frame)%2 != 0 {
		return nil, errors.New("pcm frame must contain 16-bit samples")
	}
	out := make([]byte, len(frame)/2)
	for i := 0; i < len(out); i++ {
		sample := int16(frame[2*i]) | int16(frame[2*i+1])<<8
		if c.codec == CodecPCMA {
			out[i] = linearToALaw(sample)
		} else {
			out[i] = linearToMuLaw(sample)
		}
	}
	return out, nil
}

func (c *G711Codec) DecodeToPCM(payload []byte) ([]byte, error) {
	out := make([]byte, len(payload)*2)
	for i, b := range payload {
		var sample int16
		if c.codec == CodecPCMA {
			sample = aLawToLinear(b)
		} else {
			sample = muLawToLinear(b)
		}
		out[2*i] = byte(sample)
		out[2*i+1] = byte(sample >> 8)
	}
	return out, nil
}

func PayloadTypeForCodec(codec Codec) (uint8, error) {
	switch codec {
	case CodecPCMU:
		return 0, nil
	case CodecPCMA:
		return 8, nil
	default:
		return 0, errors.New("unsupported codec")
	}
}

func ParseCodec(v string) (Codec, error) {
	switch v {
	case string(CodecPCMU):
		return CodecPCMU, nil
	case string(CodecPCMA):
		return CodecPCMA, nil
	default:
		return "", errors.New("unsupported codec")
	}
}

// G.711 conversion tables/logic derived from the standard companding rules.
func linearToMuLaw(sample int16) byte {
	const (
		muLawBias = 0x84
		clip      = 32635
	)
	pcm := int(sample)
	sign := byte(0)
	if pcm < 0 {
		pcm = -pcm
		sign = 0x80
	}
	if pcm > clip {
		pcm = clip
	}
	pcm += muLawBias

	segment := uint8(0)
	for segEnd := 0x1F; segment < 8 && pcm > segEnd; segment++ {
		segEnd = (segEnd << 1) | 1
	}
	mantissa := byte((pcm >> (segment + 3)) & 0x0F)
	return ^(sign | (segment << 4) | mantissa)
}

func muLawToLinear(mu byte) int16 {
	mu = ^mu
	sign := mu & 0x80
	exponent := (mu >> 4) & 0x07
	mantissa := mu & 0x0F
	sample := ((int(mantissa)<<3 + 0x84) << exponent) - 0x84
	if sign != 0 {
		return int16(-sample)
	}
	return int16(sample)
}

func linearToALaw(sample int16) byte {
	pcm := int(sample)
	sign := byte(0x80)
	if pcm >= 0 {
		sign = 0
	} else {
		pcm = -pcm - 1
	}

	if pcm > 0x7FFF {
		pcm = 0x7FFF
	}

	var exponent byte
	for expMask := 0x4000; (pcm&expMask) == 0 && exponent < 7; exponent++ {
		expMask >>= 1
	}

	mantissa := byte((pcm >> (uint(11) - uint(exponent))) & 0x0F)
	alaw := sign | (exponent << 4) | mantissa
	return alaw ^ 0x55
}

func aLawToLinear(a byte) int16 {
	a ^= 0x55
	sign := a & 0x80
	exponent := (a >> 4) & 0x07
	mantissa := a & 0x0F

	sample := int(mantissa)<<4 + 8
	if exponent != 0 {
		sample += 0x100
	}
	if exponent > 1 {
		sample <<= (exponent - 1)
	}
	if sign != 0 {
		return int16(sample)
	}
	return int16(-sample)
}
