package media

// RTPPipeline is a placeholder for RTP packetization/depacketization.
type RTPPipeline struct {
	LocalIP    string
	LocalPort  int
	RemoteIP   string
	RemotePort int
}

func NewRTPPipeline(localIP string, localPort int) *RTPPipeline {
	return &RTPPipeline{
		LocalIP:   localIP,
		LocalPort: localPort,
	}
}

func (p *RTPPipeline) SetRemote(remoteIP string, remotePort int) {
	p.RemoteIP = remoteIP
	p.RemotePort = remotePort
}
