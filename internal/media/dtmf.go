package media

import (
	"encoding/binary"
	"fmt"
	"strings"
)

var dtmfDigitToEvent = map[string]uint8{
	"0": 0,
	"1": 1,
	"2": 2,
	"3": 3,
	"4": 4,
	"5": 5,
	"6": 6,
	"7": 7,
	"8": 8,
	"9": 9,
	"*": 10,
	"#": 11,
	"A": 12,
	"B": 13,
	"C": 14,
	"D": 15,
}

func ParseDTMFDigit(digit string) (uint8, error) {
	normalized := strings.ToUpper(strings.TrimSpace(digit))
	event, ok := dtmfDigitToEvent[normalized]
	if !ok {
		return 0, fmt.Errorf("unsupported dtmf digit %q", digit)
	}
	return event, nil
}

// BuildRFC2833Payload returns the 4-byte RFC2833 telephone-event payload.
func BuildRFC2833Payload(event, volume uint8, end bool, duration uint16) []byte {
	b := make([]byte, 4)
	b[0] = event
	b[1] = volume & 0x3F // keep top 2 bits clear unless setting end bit
	if end {
		b[1] |= 0x80
	}
	binary.BigEndian.PutUint16(b[2:], duration)
	return b
}
