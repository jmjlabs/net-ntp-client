package ntp

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"net"
	"strings"
	"time"
)

const (
	// PacketSize is the canonical 48-byte RFC 5905 SNTPv4 / NTPv4 header length.
	PacketSize = 48

	// ntpEpochOffsetSeconds is the delta between NTP prime epoch (1900-01-01) and Unix epoch (1970-01-01).
	ntpEpochOffsetSeconds = 2208988800

	// era1RolloverUnix marks 2036-02-07T06:28:16Z where 32-bit NTP seconds wrap into Era 1.
	era1RolloverUnix = 2085978496

	ModeClient uint8 = 3
	ModeServer uint8 = 4
)

// Timestamp models an RFC 5905 64-bit unsigned fixed-point timestamp (32-bit seconds + 32-bit fraction).
type Timestamp struct {
	Seconds  uint32 `json:"seconds"`
	Fraction uint32 `json:"fraction"`
}

// IsZero reports whether both seconds and fractional fields are zero.
func (ts Timestamp) IsZero() bool {
	return ts.Seconds == 0 && ts.Fraction == 0
}

// Equal reports exact 64-bit wire equality (used for origin-timestamp anti-spoofing verification).
func (ts Timestamp) Equal(other Timestamp) bool {
	return ts.Seconds == other.Seconds && ts.Fraction == other.Fraction
}

// FromTime converts a UTC Go time.Time into an RFC 5905 64-bit NTP Timestamp with Era-1 rollover awareness.
func FromTime(t time.Time) Timestamp {
	if t.IsZero() {
		return Timestamp{}
	}
	uSec := t.UTC().Unix()
	var ntpSec int64
	if uSec >= era1RolloverUnix {
		ntpSec = uSec - era1RolloverUnix
	} else {
		ntpSec = uSec + ntpEpochOffsetSeconds
	}
	nanos := uint64(t.UTC().Nanosecond())
	frac := uint32((nanos << 32) / 1_000_000_000)
	return Timestamp{
		Seconds:  uint32(ntpSec),
		Fraction: frac,
	}
}

// ToTime converts an RFC 5905 64-bit Timestamp into UTC time.Time (interpreting MSB=0 as NTP Era 1 >= 2036).
func (ts Timestamp) ToTime() time.Time {
	if ts.IsZero() {
		return time.Time{}
	}
	var unixSec int64
	if (ts.Seconds & 0x80000000) == 0 {
		unixSec = int64(ts.Seconds) + era1RolloverUnix
	} else {
		unixSec = int64(ts.Seconds) - ntpEpochOffsetSeconds
	}
	nanos := (uint64(ts.Fraction) * 1_000_000_000) >> 32
	return time.Unix(unixSec, int64(nanos)).UTC()
}

// Packet represents a 48-byte RFC 5905 NTPv4 protocol header.
type Packet struct {
	Leap           uint8     `json:"leap"`
	Version        uint8     `json:"version"`
	Mode           uint8     `json:"mode"`
	Stratum        uint8     `json:"stratum"`
	Poll           int8      `json:"poll"`
	Precision      int8      `json:"precision"`
	RootDelayFixed uint32    `json:"root_delay_fixed"`
	RootDispFixed  uint32    `json:"root_disp_fixed"`
	ReferenceID    uint32    `json:"reference_id"`
	RefTime        Timestamp `json:"ref_time"`
	OrgTime        Timestamp `json:"org_time"`
	RxTime         Timestamp `json:"rx_time"`
	TxTime         Timestamp `json:"tx_time"`
}

// NewClientRequest builds a 48-byte NTPv4 Mode-3 client query stamped with transmitTime.
func NewClientRequest(transmitTime time.Time) Packet {
	return Packet{
		Leap:    0,
		Version: 4,
		Mode:    ModeClient,
		Poll:    4,
		TxTime:  FromTime(transmitTime),
	}
}

// ReferenceString formats ReferenceID as an ASCII identifier for Stratum 0/1 (e.g. "GPS", "RATE")
// or an IPv4 dotted-quad reference for Stratum >= 2.
func (p Packet) ReferenceString() string {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], p.ReferenceID)
	if p.Stratum <= 1 {
		clean := strings.TrimRight(string(b[:]), "\x00 ")
		for _, r := range clean {
			if r < 32 || r > 126 {
				return fmt.Sprintf("0x%08x", p.ReferenceID)
			}
		}
		return clean
	}
	return net.IPv4(b[0], b[1], b[2], b[3]).String()
}

// RootDelay converts the 32-bit NTP short-format (16.16 fixed-point) root delay into time.Duration.
func (p Packet) RootDelay() time.Duration {
	secs := float64(p.RootDelayFixed) / 65536.0
	return time.Duration(math.Round(secs * float64(time.Second)))
}

// RootDispersion converts the 32-bit NTP short-format (16.16 fixed-point) root dispersion into time.Duration.
func (p Packet) RootDispersion() time.Duration {
	secs := float64(p.RootDispFixed) / 65536.0
	return time.Duration(math.Round(secs * float64(time.Second)))
}

// Marshal serializes p into its canonical 48-byte big-endian wire representation.
func (p Packet) Marshal() []byte {
	buf := make([]byte, PacketSize)
	li := (p.Leap & 0x03) << 6
	vn := (p.Version & 0x07) << 3
	md := p.Mode & 0x07
	buf[0] = li | vn | md
	buf[1] = p.Stratum
	buf[2] = byte(p.Poll)
	buf[3] = byte(p.Precision)

	binary.BigEndian.PutUint32(buf[4:8], p.RootDelayFixed)
	binary.BigEndian.PutUint32(buf[8:12], p.RootDispFixed)
	binary.BigEndian.PutUint32(buf[12:16], p.ReferenceID)

	putTimestamp(buf[16:24], p.RefTime)
	putTimestamp(buf[24:32], p.OrgTime)
	putTimestamp(buf[32:40], p.RxTime)
	putTimestamp(buf[40:48], p.TxTime)
	return buf
}

// Unmarshal decodes a binary wire NTP frame (at least 48 bytes) into a Packet.
func Unmarshal(raw []byte) (Packet, error) {
	if len(raw) < PacketSize {
		return Packet{}, errors.New("ntp packet shorter than 48 bytes")
	}
	first := raw[0]
	p := Packet{
		Leap:           (first >> 6) & 0x03,
		Version:        (first >> 3) & 0x07,
		Mode:           first & 0x07,
		Stratum:        raw[1],
		Poll:           int8(raw[2]),
		Precision:      int8(raw[3]),
		RootDelayFixed: binary.BigEndian.Uint32(raw[4:8]),
		RootDispFixed:  binary.BigEndian.Uint32(raw[8:12]),
		ReferenceID:    binary.BigEndian.Uint32(raw[12:16]),
		RefTime:        readTimestamp(raw[16:24]),
		OrgTime:        readTimestamp(raw[24:32]),
		RxTime:         readTimestamp(raw[32:40]),
		TxTime:         readTimestamp(raw[40:48]),
	}
	return p, nil
}

func putTimestamp(dst []byte, ts Timestamp) {
	binary.BigEndian.PutUint32(dst[0:4], ts.Seconds)
	binary.BigEndian.PutUint32(dst[4:8], ts.Fraction)
}

func readTimestamp(src []byte) Timestamp {
	return Timestamp{
		Seconds:  binary.BigEndian.Uint32(src[0:4]),
		Fraction: binary.BigEndian.Uint32(src[4:8]),
	}
}
