package media

import (
	"encoding/base64"
	"errors"
	"fmt"
	"strings"

	psrtp "github.com/pion/srtp/v3"
)

const (
	sdesProfile80 = "AES_CM_128_HMAC_SHA1_80"
	sdesProfile32 = "AES_CM_128_HMAC_SHA1_32"
)

type SDESKeys struct {
	CryptoSuite string
	MasterKey   []byte
	MasterSalt  []byte
}

// SRTPPipeline is a placeholder for SRTP setup and protection.
type SRTPPipeline struct {
	Enabled bool
	Send    *psrtp.Context
	Recv    *psrtp.Context
}

func NewSRTPPipeline(localKeys, remoteKeys SDESKeys) (*SRTPPipeline, error) {
	if len(localKeys.MasterKey) == 0 || len(remoteKeys.MasterKey) == 0 {
		return nil, errors.New("missing srtp key material")
	}

	profile, err := profileFromSDES(remoteKeys.CryptoSuite)
	if err != nil {
		return nil, err
	}

	send, err := psrtp.CreateContext(localKeys.MasterKey, localKeys.MasterSalt, profile)
	if err != nil {
		return nil, fmt.Errorf("create srtp send context: %w", err)
	}
	recv, err := psrtp.CreateContext(remoteKeys.MasterKey, remoteKeys.MasterSalt, profile)
	if err != nil {
		return nil, fmt.Errorf("create srtp recv context: %w", err)
	}
	return &SRTPPipeline{
		Enabled: true,
		Send:    send,
		Recv:    recv,
	}, nil
}

func profileFromSDES(s string) (psrtp.ProtectionProfile, error) {
	switch strings.ToUpper(strings.TrimSpace(s)) {
	case sdesProfile80:
		return psrtp.ProtectionProfileAes128CmHmacSha1_80, nil
	case sdesProfile32:
		return psrtp.ProtectionProfileAes128CmHmacSha1_32, nil
	default:
		return 0, fmt.Errorf("unsupported srtp crypto suite: %s", s)
	}
}

func ParseInlineKey(inline string) (key []byte, salt []byte, err error) {
	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(inline))
	if err != nil {
		return nil, nil, err
	}
	if len(decoded) < 30 {
		return nil, nil, errors.New("inline key too short")
	}
	key = append([]byte(nil), decoded[:16]...)
	salt = append([]byte(nil), decoded[16:30]...)
	return key, salt, nil
}
