package sip

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/emiago/sipgo"
	sips "github.com/emiago/sipgo/sip"

	"voice-client-go/internal/media"
)

type Client struct {
	Config Config

	mu     sync.Mutex
	ua     *sipgo.UserAgent
	client *sipgo.Client
	server *sipgo.Server
	dialog *sipgo.DialogClientSession
	cache  *sipgo.DialogClientCache

	onRemoteBye func()
}

type Config struct {
	ServerIP   string
	ServerPort int
	Transport  string
	LocalIP    string
	FromNumber string
	UseMTLS    bool
	TLSConfig  *tls.Config
}

type InviteResult struct {
	CallID     string
	RemoteSDP  SDPMedia
	LocalSDES  *media.SDESKeys
	RemoteSDES *media.SDESKeys
}

func NewClient(cfg Config) *Client {
	return &Client{Config: cfg}
}

func (c *Client) SetOnRemoteBye(fn func()) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.onRemoteBye = fn
}

func (c *Client) Start() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.client != nil {
		return nil
	}
	uaOpts := []sipgo.UserAgentOption{
		sipgo.WithUserAgent("voice-client-go"),
	}
	if c.Config.TLSConfig != nil {
		uaOpts = append(uaOpts, sipgo.WithUserAgenTLSConfig(c.Config.TLSConfig))
	}

	ua, err := sipgo.NewUA(uaOpts...)
	if err != nil {
		return err
	}

	addr := fmt.Sprintf("%s:0", c.Config.LocalIP)
	cli, err := sipgo.NewClient(ua, sipgo.WithClientConnectionAddr(addr))
	if err != nil {
		_ = ua.Close()
		return err
	}
	srv, err := sipgo.NewServer(ua)
	if err != nil {
		_ = ua.Close()
		return err
	}

	contact := sips.ContactHeader{
		Address: sips.Uri{
			User: c.Config.FromNumber,
			Host: c.Config.LocalIP,
		},
	}
	cache := sipgo.NewDialogClientCache(cli, contact)

	srv.OnBye(func(req *sips.Request, tx sips.ServerTransaction) {
		_ = cache.ReadBye(req, tx)
		c.mu.Lock()
		c.dialog = nil
		cb := c.onRemoteBye
		c.mu.Unlock()
		if cb != nil {
			cb()
		}
	})

	c.ua = ua
	c.client = cli
	c.server = srv
	c.cache = cache
	return nil
}

func (c *Client) Stop() error {
	c.mu.Lock()
	defer c.mu.Unlock()

	if c.dialog != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = c.dialog.Bye(ctx)
		cancel()
		c.dialog = nil
	}
	if c.ua != nil {
		_ = c.ua.Close()
	}
	c.client = nil
	c.server = nil
	c.cache = nil
	c.ua = nil
	return nil
}

func (c *Client) Invite(ctx context.Context, number string, localSDP string) (InviteResult, error) {
	c.mu.Lock()
	cache := c.cache
	c.mu.Unlock()
	if cache == nil {
		return InviteResult{}, errors.New("sip client not started")
	}

	recipient := sips.Uri{
		User: number,
		Host: c.Config.ServerIP,
		Port: c.Config.ServerPort,
	}
	if strings.EqualFold(c.Config.Transport, "tls") {
		recipient.UriParams = sips.NewParams()
		recipient.UriParams.Add("transport", "tls")
	} else {
		recipient.UriParams = sips.NewParams()
		recipient.UriParams.Add("transport", "udp")
	}

	from := &sips.FromHeader{
		Address: sips.Uri{
			User: c.Config.FromNumber,
			Host: c.Config.LocalIP,
		},
		Params: sips.NewParams(),
	}
	from.Params.Add("tag", fmt.Sprintf("%d", time.Now().UnixNano()))
	to := &sips.ToHeader{Address: recipient}
	contentType := sips.ContentTypeHeader("application/sdp")
	supported := sips.NewHeader("Supported", "timer")
	sessionExpires := sips.NewHeader("Session-Expires", "1800")
	minSE := sips.NewHeader("Min-SE", "1800")

	dlg, err := cache.Invite(ctx, recipient, []byte(localSDP), from, to, &contentType, supported, sessionExpires, minSE)
	if err != nil {
		return InviteResult{}, err
	}

	if err := dlg.WaitAnswer(ctx, sipgo.AnswerOptions{}); err != nil {
		dlg.Close()
		return InviteResult{}, err
	}
	if dlg.InviteResponse == nil {
		dlg.Close()
		return InviteResult{}, errors.New("invite completed without final response")
	}
	if !dlg.InviteResponse.IsSuccess() {
		dlg.Close()
		return InviteResult{}, fmt.Errorf("invite failed: %d %s", dlg.InviteResponse.StatusCode, dlg.InviteResponse.Reason)
	}
	if err := dlg.Ack(ctx); err != nil {
		dlg.Close()
		return InviteResult{}, err
	}

	remote, err := ParseAnswer(dlg.InviteResponse.Body())
	if err != nil {
		dlg.Close()
		return InviteResult{}, err
	}

	callID := ""
	if h := dlg.InviteRequest.CallID(); h != nil {
		callID = h.Value()
	}

	c.mu.Lock()
	c.dialog = dlg
	c.mu.Unlock()

	return InviteResult{
		CallID:     callID,
		RemoteSDP:  remote,
		RemoteSDES: remote.RemoteSDES,
	}, nil
}

func (c *Client) Bye(ctx context.Context) error {
	c.mu.Lock()
	dlg := c.dialog
	c.mu.Unlock()

	if dlg == nil {
		return nil
	}
	if err := dlg.Bye(ctx); err != nil {
		return err
	}
	c.mu.Lock()
	c.dialog = nil
	c.mu.Unlock()
	return nil
}
