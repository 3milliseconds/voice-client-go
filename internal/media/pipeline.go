package media

import "context"

// Pipeline models the runtime channels/goroutine ownership for one call session.
// This is structural only; worker logic is intentionally not implemented yet.
type Pipeline struct {
	Ctx    context.Context
	Cancel context.CancelFunc

	BrowserPCMIn chan []byte
	OutboundRTP  chan []byte
	InboundPCM   chan []byte
	SignalOut    chan []byte
}

func NewPipeline(ctx context.Context, cancel context.CancelFunc) *Pipeline {
	return &Pipeline{
		Ctx:          ctx,
		Cancel:       cancel,
		BrowserPCMIn: make(chan []byte, 64),
		OutboundRTP:  make(chan []byte, 64),
		InboundPCM:   make(chan []byte, 64),
		SignalOut:    make(chan []byte, 32),
	}
}
