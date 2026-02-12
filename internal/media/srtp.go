package media

// SRTPPipeline is a placeholder for SRTP setup and protection.
type SRTPPipeline struct {
	Enabled bool
}

func NewSRTPPipeline(enabled bool) *SRTPPipeline {
	return &SRTPPipeline{Enabled: enabled}
}
