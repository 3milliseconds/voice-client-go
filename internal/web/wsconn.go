package web

import (
	"bufio"
	"crypto/sha1"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
)

const (
	wsOpContinuation = 0x0
	wsOpText         = 0x1
	wsOpBinary       = 0x2
	wsOpClose        = 0x8
	wsOpPing         = 0x9
	wsOpPong         = 0xA

	wsMaxPayloadSize = 2 << 20 // 2 MiB guardrail
)

var errWebSocketClosed = errors.New("websocket closed")

type wsConn struct {
	conn    net.Conn
	reader  *bufio.Reader
	writer  *bufio.Writer
	writeMu sync.Mutex
}

func acceptWebSocket(w http.ResponseWriter, r *http.Request) (*wsConn, error) {
	if r.Method != http.MethodGet {
		return nil, errors.New("websocket requires GET")
	}
	if !headerContainsToken(r.Header.Get("Connection"), "upgrade") {
		return nil, errors.New("missing Connection: Upgrade")
	}
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		return nil, errors.New("missing Upgrade: websocket")
	}

	key := strings.TrimSpace(r.Header.Get("Sec-WebSocket-Key"))
	if key == "" {
		return nil, errors.New("missing Sec-WebSocket-Key")
	}

	hj, ok := w.(http.Hijacker)
	if !ok {
		return nil, errors.New("http server does not support hijacking")
	}

	conn, rw, err := hj.Hijack()
	if err != nil {
		return nil, fmt.Errorf("hijack failed: %w", err)
	}

	accept := websocketAccept(key)
	resp := "HTTP/1.1 101 Switching Protocols\r\n" +
		"Upgrade: websocket\r\n" +
		"Connection: Upgrade\r\n" +
		"Sec-WebSocket-Accept: " + accept + "\r\n" +
		"\r\n"
	if _, err := rw.WriteString(resp); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("upgrade write failed: %w", err)
	}
	if err := rw.Flush(); err != nil {
		_ = conn.Close()
		return nil, fmt.Errorf("upgrade flush failed: %w", err)
	}

	return &wsConn{
		conn:   conn,
		reader: rw.Reader,
		writer: rw.Writer,
	}, nil
}

func (c *wsConn) Close() error {
	_ = c.writeControl(wsOpClose, nil)
	return c.conn.Close()
}

func (c *wsConn) ReadMessage() (opcode byte, payload []byte, err error) {
	for {
		opcode, payload, err = c.readFrame()
		if err != nil {
			return 0, nil, err
		}

		switch opcode {
		case wsOpText, wsOpBinary:
			return opcode, payload, nil
		case wsOpPing:
			if err := c.writeControl(wsOpPong, payload); err != nil {
				return 0, nil, err
			}
		case wsOpPong:
			// Ignore.
		case wsOpClose:
			_ = c.writeControl(wsOpClose, nil)
			return 0, nil, errWebSocketClosed
		case wsOpContinuation:
			return 0, nil, errors.New("fragmented frames are not supported")
		default:
			return 0, nil, fmt.Errorf("unsupported opcode %d", opcode)
		}
	}
}

func (c *wsConn) WriteText(payload []byte) error {
	return c.writeFrame(wsOpText, payload)
}

func (c *wsConn) WriteBinary(payload []byte) error {
	return c.writeFrame(wsOpBinary, payload)
}

func (c *wsConn) readFrame() (opcode byte, payload []byte, err error) {
	var header [2]byte
	if _, err := io.ReadFull(c.reader, header[:]); err != nil {
		return 0, nil, err
	}

	fin := header[0]&0x80 != 0
	opcode = header[0] & 0x0f
	if !fin {
		return 0, nil, errors.New("fragmented frames are not supported")
	}

	masked := header[1]&0x80 != 0
	if !masked {
		return 0, nil, errors.New("client frames must be masked")
	}

	payloadLen := uint64(header[1] & 0x7f)
	switch payloadLen {
	case 126:
		var ext [2]byte
		if _, err := io.ReadFull(c.reader, ext[:]); err != nil {
			return 0, nil, err
		}
		payloadLen = uint64(binary.BigEndian.Uint16(ext[:]))
	case 127:
		var ext [8]byte
		if _, err := io.ReadFull(c.reader, ext[:]); err != nil {
			return 0, nil, err
		}
		payloadLen = binary.BigEndian.Uint64(ext[:])
	}
	if payloadLen > wsMaxPayloadSize {
		return 0, nil, fmt.Errorf("payload too large: %d", payloadLen)
	}

	var maskKey [4]byte
	if _, err := io.ReadFull(c.reader, maskKey[:]); err != nil {
		return 0, nil, err
	}

	payload = make([]byte, payloadLen)
	if _, err := io.ReadFull(c.reader, payload); err != nil {
		return 0, nil, err
	}
	for i := range payload {
		payload[i] ^= maskKey[i%4]
	}
	return opcode, payload, nil
}

func (c *wsConn) writeControl(opcode byte, payload []byte) error {
	return c.writeFrame(opcode, payload)
}

func (c *wsConn) writeFrame(opcode byte, payload []byte) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if len(payload) > wsMaxPayloadSize {
		return fmt.Errorf("payload too large: %d", len(payload))
	}

	finOpcode := byte(0x80) | (opcode & 0x0f)
	if err := c.writer.WriteByte(finOpcode); err != nil {
		return err
	}

	n := len(payload)
	switch {
	case n < 126:
		if err := c.writer.WriteByte(byte(n)); err != nil {
			return err
		}
	case n <= 0xffff:
		if err := c.writer.WriteByte(126); err != nil {
			return err
		}
		var ext [2]byte
		binary.BigEndian.PutUint16(ext[:], uint16(n))
		if _, err := c.writer.Write(ext[:]); err != nil {
			return err
		}
	default:
		if err := c.writer.WriteByte(127); err != nil {
			return err
		}
		var ext [8]byte
		binary.BigEndian.PutUint64(ext[:], uint64(n))
		if _, err := c.writer.Write(ext[:]); err != nil {
			return err
		}
	}

	if _, err := c.writer.Write(payload); err != nil {
		return err
	}
	return c.writer.Flush()
}

func websocketAccept(key string) string {
	hash := sha1.Sum([]byte(key + "258EAFA5-E914-47DA-95CA-C5AB0DC85B11"))
	return base64.StdEncoding.EncodeToString(hash[:])
}

func headerContainsToken(value, token string) bool {
	for _, part := range strings.Split(value, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return true
		}
	}
	return false
}
