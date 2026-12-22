package ntp

import (
	"context"
	"errors"
	"fmt"
	"math"
	"net"
	"sort"
	"time"
)

// ExchangeFunc transmits a 48-byte NTP request to serverAddr and returns raw reply bytes plus local T4 arrival time.
type ExchangeFunc func(ctx context.Context, serverAddr string, reqBytes []byte, t1 time.Time) ([]byte, time.Time, error)

// ClockFunc returns the current local system UTC clock reading.
type ClockFunc func() time.Time

// Sample captures a validated 4-timestamp RFC 5905 measurement from a single NTP exchange.
type Sample struct {
	Server         string        `json:"server"`
	Stratum        uint8         `json:"stratum"`
	Leap           uint8         `json:"leap"`
	Reference      string        `json:"reference"`
	ClockOffset    time.Duration `json:"clock_offset_ns"`
	OffsetMs       float64       `json:"offset_ms"`
	RoundTripDelay time.Duration `json:"rtt_ns"`
	RTTMs          float64       `json:"rtt_ms"`
	RootDelay      time.Duration `json:"root_delay_ns"`
	RootDispersion time.Duration `json:"root_dispersion_ns"`
	AdjustedTime   time.Time     `json:"adjusted_time"`
	KissCode       string        `json:"kiss_code,omitempty"`
}

// QuorumResult summarizes a multi-sample / multi-server filtered synchronization run.
type QuorumResult struct {
	Best         Sample   `json:"best"`
	Samples      []Sample `json:"samples"`
	JitterMs     float64  `json:"jitter_ms"`
	MeanOffsetMs float64  `json:"mean_offset_ms"`
	RequestHex   string   `json:"request_hex,omitempty"`
	ReplyHex     string   `json:"reply_hex,omitempty"`
}

// Client queries NTPv4 servers and applies RFC 5905 anti-spoofing, Kiss-o'-Death, and minimum-delay clock filtering.
type Client struct {
	Timeout  time.Duration
	Samples  int
	Clock    ClockFunc
	Exchange ExchangeFunc
}

// NewClient constructs an RFC 5905 SNTPv4 Client with safe defaults.
func NewClient(timeout time.Duration, samplesPerServer int) *Client {
	if timeout <= 0 {
		timeout = 3 * time.Second
	}
	if samplesPerServer <= 0 {
		samplesPerServer = 4
	}
	return &Client{
		Timeout:  timeout,
		Samples:  samplesPerServer,
		Clock:    time.Now,
		Exchange: nil,
	}
}

// QuerySingle performs one validated 4-timestamp exchange against serverAddr.
func (c *Client) QuerySingle(ctx context.Context, serverAddr string) (Sample, []byte, []byte, error) {
	addr := normalizeNTPAddr(serverAddr)
	clk := c.Clock
	if clk == nil {
		clk = time.Now
	}
	ex := c.Exchange
	if ex == nil {
		ex = c.udpExchange
	}

	t1 := clk().UTC()
	reqPkt := NewClientRequest(t1)
	reqRaw := reqPkt.Marshal()

	replyRaw, t4, err := ex(ctx, addr, reqRaw, t1)
	if err != nil {
		return Sample{}, reqRaw, nil, err
	}
	resp, err := Unmarshal(replyRaw)
	if err != nil {
		return Sample{}, reqRaw, replyRaw, err
	}

	sample, err := EvaluateExchange(addr, reqPkt, resp, t1, t4)
	return sample, reqRaw, replyRaw, err
}

// EvaluateExchange validates RFC 5905 invariants and computes clock offset theta and round-trip delay delta.
func EvaluateExchange(server string, req Packet, resp Packet, t1 time.Time, t4 time.Time) (Sample, error) {
	if resp.Mode != ModeServer {
		return Sample{}, fmt.Errorf("unexpected NTP response mode %d (want 4)", resp.Mode)
	}
	if resp.Version < 3 || resp.Version > 4 {
		return Sample{}, fmt.Errorf("unsupported NTP protocol version %d", resp.Version)
	}
	if resp.Stratum == 0 {
		kod := resp.ReferenceString()
		return Sample{
			Server:   server,
			Stratum:  0,
			KissCode: kod,
		}, fmt.Errorf("server returned Stratum-0 Kiss-o'-Death (%s)", kod)
	}
	if resp.Stratum > 15 {
		return Sample{}, errors.New("server clock unsynchronized (stratum > 15)")
	}
	if resp.Leap == 3 {
		return Sample{}, errors.New("server leap indicator 3 (alarm condition: clock unsynchronized)")
	}
	if resp.TxTime.IsZero() {
		return Sample{}, errors.New("server transmit timestamp is zero")
	}
	if !resp.OrgTime.Equal(req.TxTime) {
		return Sample{}, errors.New("originate timestamp mismatch (possible off-path spoofing)")
	}

	t2 := resp.RxTime.ToTime()
	t3 := resp.TxTime.ToTime()

	// RFC 5905 Section 8:
	// theta (offset) = ((T2 - T1) + (T3 - T4)) / 2
	// delta (delay)  = (T4 - T1) - (T3 - T2)
	d21 := t2.Sub(t1)
	d34 := t3.Sub(t4)
	offset := (d21 + d34) / 2
	delay := t4.Sub(t1) - t3.Sub(t2)
	if delay < 0 {
		delay = 0
	}

	return Sample{
		Server:         server,
		Stratum:        resp.Stratum,
		Leap:           resp.Leap,
		Reference:      resp.ReferenceString(),
		ClockOffset:    offset,
		OffsetMs:       float64(offset.Microseconds()) / 1000.0,
		RoundTripDelay: delay,
		RTTMs:          float64(delay.Microseconds()) / 1000.0,
		RootDelay:      resp.RootDelay(),
		RootDispersion: resp.RootDispersion(),
		AdjustedTime:   t4.Add(offset).UTC(),
	}, nil
}

// QueryQuorum collects c.Samples measurements across servers and selects the minimum-delay RFC 5905 clock filter sample.
func (c *Client) QueryQuorum(ctx context.Context, servers []string) (*QuorumResult, error) {
	if len(servers) == 0 {
		return nil, errors.New("at least one NTP server is required")
	}
	rounds := c.Samples
	if rounds <= 0 {
		rounds = 1
	}

	var collected []Sample
	var firstReq []byte
	var firstRep []byte
	var lastErr error

	for _, srv := range servers {
		for i := 0; i < rounds; i++ {
			s, rq, rp, err := c.QuerySingle(ctx, srv)
			if firstReq == nil && len(rq) > 0 {
				firstReq = rq
			}
			if firstRep == nil && len(rp) > 0 {
				firstRep = rp
			}
			if err != nil {
				lastErr = err
				continue
			}
			collected = append(collected, s)
		}
	}

	if len(collected) == 0 {
		return nil, lastErr
	}

	sorted := make([]Sample, len(collected))
	copy(sorted, collected)
	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].RoundTripDelay == sorted[j].RoundTripDelay {
			return sorted[i].Stratum < sorted[j].Stratum
		}
		return sorted[i].RoundTripDelay < sorted[j].RoundTripDelay
	})
	best := sorted[0]

	var sumOff float64
	for _, s := range collected {
		sumOff += s.OffsetMs
	}
	meanOff := sumOff / float64(len(collected))

	var sqDiff float64
	for _, s := range collected {
		diff := s.OffsetMs - best.OffsetMs
		sqDiff += diff * diff
	}
	jitter := 0.0
	if len(collected) > 1 {
		jitter = math.Sqrt(sqDiff / float64(len(collected)))
	}

	return &QuorumResult{
		Best:         best,
		Samples:      collected,
		JitterMs:     math.Round(jitter*1000) / 1000,
		MeanOffsetMs: math.Round(meanOff*1000) / 1000,
		RequestHex:   fmt.Sprintf("%x", firstReq),
		ReplyHex:     fmt.Sprintf("%x", firstRep),
	}, nil
}

func (c *Client) udpExchange(ctx context.Context, addr string, reqBytes []byte, _ time.Time) ([]byte, time.Time, error) {
	dialer := &net.Dialer{Timeout: c.Timeout}
	conn, err := dialer.DialContext(ctx, "udp", addr)
	if err != nil {
		return nil, time.Time{}, err
	}
	defer conn.Close()

	_ = conn.SetDeadline(time.Now().Add(c.Timeout))
	if _, err := conn.Write(reqBytes); err != nil {
		return nil, time.Time{}, err
	}
	buf := make([]byte, 128)
	n, err := conn.Read(buf)
	t4 := c.Clock().UTC()
	if err != nil {
		return nil, time.Time{}, err
	}
	return buf[:n], t4, nil
}

func normalizeNTPAddr(s string) string {
	if _, _, err := net.SplitHostPort(s); err == nil {
		return s
	}
	return net.JoinHostPort(s, "123")
}
