package sip

// Dialog is a placeholder for SIP dialog metadata.
type Dialog struct {
	CallID string
	State  DialogState
}

// DialogState is a placeholder for SIP call state machine values.
type DialogState string

const (
	DialogStateIdle DialogState = "idle"
)
