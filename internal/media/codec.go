package media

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
