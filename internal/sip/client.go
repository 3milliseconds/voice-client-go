package sip

// Client is a placeholder for SIP transport/dialog behavior.
type Client struct {
	Config Config
}

type Config struct {
	ServerIP   string
	ServerPort int
	Transport  string
	LocalIP    string
	UseMTLS    bool
}

func NewClient(cfg Config) *Client {
	return &Client{Config: cfg}
}

func (c *Client) Start() error {
	// TODO: initialize SIP stack and register callbacks.
	return nil
}

func (c *Client) Stop() error {
	// TODO: stop SIP transport/dialog state.
	return nil
}
