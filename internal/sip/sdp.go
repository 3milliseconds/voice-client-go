package sip

import (
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"voice-client-go/internal/media"
)

type SDPMedia struct {
	RemoteIP        string
	RemotePort      int
	Codec           media.Codec
	PayloadType     uint8
	DTMFPayloadType uint8
	RemoteSDES      *media.SDESKeys
}

func BuildOffer(localIP string, localPort int, codecs []media.Codec, srtpMode string) (string, *media.SDESKeys, error) {
	if len(codecs) == 0 {
		return "", nil, errors.New("at least one codec is required")
	}

	builder := strings.Builder{}
	builder.WriteString("v=0\r\n")
	builder.WriteString(fmt.Sprintf("o=- 0 0 IN IP4 %s\r\n", localIP))
	builder.WriteString("s=voice-client-go\r\n")
	builder.WriteString(fmt.Sprintf("c=IN IP4 %s\r\n", localIP))
	builder.WriteString("t=0 0\r\n")

	transport := "RTP/AVP"
	if strings.EqualFold(srtpMode, "mandatory") {
		transport = "RTP/SAVP"
	}

	seen := make(map[media.Codec]bool, len(codecs))
	payloads := make([]string, 0, len(codecs)+1)
	rtpmapLines := make([]string, 0, len(codecs)+1)
	for _, codec := range codecs {
		if seen[codec] {
			continue
		}
		pt, err := media.PayloadTypeForCodec(codec)
		if err != nil {
			return "", nil, err
		}
		seen[codec] = true
		payloads = append(payloads, strconv.Itoa(int(pt)))
		switch codec {
		case media.CodecPCMU:
			rtpmapLines = append(rtpmapLines, "a=rtpmap:0 PCMU/8000\r\n")
		case media.CodecPCMA:
			rtpmapLines = append(rtpmapLines, "a=rtpmap:8 PCMA/8000\r\n")
		}
	}
	payloads = append(payloads, "101")

	builder.WriteString(fmt.Sprintf("m=audio %d %s %s\r\n", localPort, transport, strings.Join(payloads, " ")))
	for _, line := range rtpmapLines {
		builder.WriteString(line)
	}
	builder.WriteString("a=rtpmap:101 telephone-event/8000\r\n")
	builder.WriteString("a=fmtp:101 0-15\r\n")
	builder.WriteString("a=ptime:20\r\n")
	builder.WriteString("a=sendrecv\r\n")

	if strings.EqualFold(srtpMode, "mandatory") {
		local, err := generateLocalSDES()
		if err != nil {
			return "", nil, err
		}
		inline := base64.StdEncoding.EncodeToString(append(append([]byte(nil), local.MasterKey...), local.MasterSalt...))
		builder.WriteString(fmt.Sprintf("a=crypto:1 %s inline:%s\r\n", local.CryptoSuite, inline))
		return builder.String(), &local, nil
	}

	return builder.String(), nil, nil
}

func ParseAnswer(body []byte) (SDPMedia, error) {
	s := string(body)
	lines := strings.Split(s, "\n")

	out := SDPMedia{
		Codec:           media.CodecPCMU,
		PayloadType:     0,
		DTMFPayloadType: 101,
	}

	for _, raw := range lines {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" {
			continue
		}
		switch {
		case strings.HasPrefix(line, "c=IN IP4 "):
			out.RemoteIP = strings.TrimSpace(strings.TrimPrefix(line, "c=IN IP4 "))
		case strings.HasPrefix(line, "m=audio "):
			parts := strings.Fields(line)
			if len(parts) >= 4 {
				port, err := strconv.Atoi(parts[1])
				if err == nil {
					out.RemotePort = port
				}
				for _, p := range parts[3:] {
					if p == "101" {
						out.DTMFPayloadType = 101
						continue
					}
					if p == "0" {
						out.PayloadType = 0
						out.Codec = media.CodecPCMU
						break
					}
					if p == "8" {
						out.PayloadType = 8
						out.Codec = media.CodecPCMA
						break
					}
				}
			}
		case strings.HasPrefix(line, "a=rtpmap:"):
			m := strings.TrimPrefix(line, "a=rtpmap:")
			p := strings.SplitN(m, " ", 2)
			if len(p) != 2 {
				continue
			}
			pt, err := strconv.Atoi(p[0])
			if err != nil {
				continue
			}
			codec := strings.ToUpper(strings.TrimSpace(strings.SplitN(p[1], "/", 2)[0]))
			switch codec {
			case "PCMU":
				out.PayloadType = uint8(pt)
				out.Codec = media.CodecPCMU
			case "PCMA":
				out.PayloadType = uint8(pt)
				out.Codec = media.CodecPCMA
			case "TELEPHONE-EVENT":
				out.DTMFPayloadType = uint8(pt)
			}
		case strings.HasPrefix(line, "a=crypto:"):
			keys, err := parseRemoteSDES(line)
			if err == nil {
				out.RemoteSDES = &keys
			}
		}
	}

	if out.RemoteIP == "" || out.RemotePort == 0 {
		return SDPMedia{}, errors.New("missing remote RTP endpoint in SDP")
	}
	return out, nil
}

func parseRemoteSDES(line string) (media.SDESKeys, error) {
	// Example: a=crypto:1 AES_CM_128_HMAC_SHA1_80 inline:BASE64
	fields := strings.Fields(strings.TrimPrefix(line, "a=crypto:"))
	if len(fields) < 3 {
		return media.SDESKeys{}, errors.New("invalid crypto line")
	}
	suite := strings.TrimSpace(fields[1])
	inline := ""
	for _, f := range fields[2:] {
		if strings.HasPrefix(f, "inline:") {
			inline = strings.TrimPrefix(f, "inline:")
			break
		}
	}
	if inline == "" {
		return media.SDESKeys{}, errors.New("missing inline key")
	}
	key, salt, err := media.ParseInlineKey(inline)
	if err != nil {
		return media.SDESKeys{}, err
	}
	return media.SDESKeys{
		CryptoSuite: suite,
		MasterKey:   key,
		MasterSalt:  salt,
	}, nil
}

func generateLocalSDES() (media.SDESKeys, error) {
	key := make([]byte, 16)
	salt := make([]byte, 14)
	if _, err := rand.Read(key); err != nil {
		return media.SDESKeys{}, err
	}
	if _, err := rand.Read(salt); err != nil {
		return media.SDESKeys{}, err
	}
	return media.SDESKeys{
		CryptoSuite: "AES_CM_128_HMAC_SHA1_80",
		MasterKey:   key,
		MasterSalt:  salt,
	}, nil
}
