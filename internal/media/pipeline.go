package media

import "context"

// Lifecycle owns cancellation for per-session workers.
type Lifecycle struct {
	Ctx    context.Context
	Cancel context.CancelFunc
}

// UplinkPipeline models browser -> backend -> RTP flow queues.
type UplinkPipeline struct {
	BrowserPCMIn chan []byte
	OutboundRTP  chan []byte
}

// DownlinkPipeline models RTP -> backend -> browser flow queues.
type DownlinkPipeline struct {
	InboundRTP    chan []byte
	BrowserPCMOut chan []byte
}

func NewLifecycle(ctx context.Context, cancel context.CancelFunc) Lifecycle {
	return Lifecycle{
		Ctx:    ctx,
		Cancel: cancel,
	}
}

func NewUplinkPipeline() *UplinkPipeline {
	return &UplinkPipeline{
		BrowserPCMIn: make(chan []byte, 64),
		OutboundRTP:  make(chan []byte, 64),
	}
}

func NewDownlinkPipeline() *DownlinkPipeline {
	return &DownlinkPipeline{
		InboundRTP:    make(chan []byte, 64),
		BrowserPCMOut: make(chan []byte, 64),
	}
}
