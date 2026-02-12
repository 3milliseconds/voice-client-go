package media

import (
	"encoding/binary"
	"errors"
	"math/rand"
	"time"

	"github.com/pion/rtp"
)

// RTPPipeline is a placeholder for RTP packetization/depacketization.
type RTPPipeline struct {
	LocalIP       string
	LocalPort     int
	RemoteIP      string
	RemotePort    int
	PayloadType   uint8
	SSRC          uint32
	Sequence      uint16
	Timestamp     uint32
	SamplesPerPkt uint32
}

func NewRTPPipeline(localIP string, localPort int, payloadType uint8) *RTPPipeline {
	seed := rand.New(rand.NewSource(time.Now().UnixNano()))
	return &RTPPipeline{
		LocalIP:       localIP,
		LocalPort:     localPort,
		PayloadType:   payloadType,
		SSRC:          seed.Uint32(),
		Sequence:      uint16(seed.Uint32()),
		Timestamp:     seed.Uint32(),
		SamplesPerPkt: 160, // 20 ms @ 8 kHz
	}
}

func (p *RTPPipeline) SetRemote(remoteIP string, remotePort int) {
	p.RemoteIP = remoteIP
	p.RemotePort = remotePort
}

func (p *RTPPipeline) Packetize(payload []byte) ([]byte, error) {
	packet := &rtp.Packet{
		Header: rtp.Header{
			Version:        2,
			Padding:        false,
			Extension:      false,
			Marker:         false,
			PayloadType:    p.PayloadType,
			SequenceNumber: p.Sequence,
			Timestamp:      p.Timestamp,
			SSRC:           p.SSRC,
		},
		Payload: payload,
	}
	raw, err := packet.Marshal()
	if err != nil {
		return nil, err
	}
	p.Sequence++
	p.Timestamp += p.SamplesPerPkt
	return raw, nil
}

func (p *RTPPipeline) Depacketize(raw []byte) (*rtp.Packet, error) {
	packet := &rtp.Packet{}
	if err := packet.Unmarshal(raw); err != nil {
		return nil, err
	}
	if packet.Header.Version != 2 {
		return nil, errors.New("invalid rtp version")
	}
	return packet, nil
}

func PeekRTPHeader(raw []byte) (rtp.Header, error) {
	var h rtp.Header
	if len(raw) < 12 {
		return h, errors.New("rtp packet too short")
	}
	if _, err := h.Unmarshal(raw); err != nil {
		return h, err
	}
	return h, nil
}

func GuessSSRC(raw []byte) uint32 {
	if len(raw) < 12 {
		return 0
	}
	return binary.BigEndian.Uint32(raw[8:12])
}
