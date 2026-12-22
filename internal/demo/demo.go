package demo

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/jmjlabs/net-ntp-client/internal/ntp"
)

// Request configures a simulated multi-sample SNTPv4 clock synchronization run.
type Request struct {
	Profile        string  `json:"profile"`
	LocalSkewMs    float64 `json:"local_skew_ms"`
	ForwardDelayMs float64 `json:"forward_delay_ms"`
	ReverseDelayMs float64 `json:"reverse_delay_ms"`
	SamplesPerHost int     `json:"samples_per_host"`
}

// Response bundles the filtered quorum telemetry, formatted trace, and 48-byte wire packets.
type Response struct {
	Quorum   *ntp.QuorumResult `json:"quorum,omitempty"`
	TraceLog string            `json:"trace_log"`
	Error    string            `json:"error,omitempty"`
}

// Engine executes real 48-byte RFC 5905 binary packet serialization, parsing, and clock filtering.
type Engine struct{}

// NewEngine constructs an interactive NTPv4 synchronization playground.
func NewEngine() *Engine {
	return &Engine{}
}

// DispatchJSON handles WebAssembly JSON invocations.
func (e *Engine) DispatchJSON(raw string) string {
	var req Request
	_ = json.Unmarshal([]byte(raw), &req)
	res := e.Execute(req)
	out, _ := json.Marshal(res)
	return string(out)
}

// Execute runs an RFC 5905 quorum sweep across virtual Stratum-1/Stratum-2 reference clocks.
func (e *Engine) Execute(req Request) Response {
	samples := req.SamplesPerHost
	if samples <= 0 || samples > 8 {
		samples = 4
	}
	fwdDelay := time.Duration(req.ForwardDelayMs * float64(time.Millisecond))
	revDelay := time.Duration(req.ReverseDelayMs * float64(time.Millisecond))
	if fwdDelay <= 0 {
		fwdDelay = 12 * time.Millisecond
	}
	if revDelay <= 0 {
		revDelay = 12 * time.Millisecond
	}
	localSkew := time.Duration(req.LocalSkewMs * float64(time.Millisecond))

	baseClientClock := time.Date(2026, 12, 22, 10, 10, 0, 0, time.UTC)
	step := 0

	cli := ntp.NewClient(2*time.Second, samples)
	cli.Clock = func() time.Time {
		step++
		return baseClientClock.Add(time.Duration(step) * 250 * time.Millisecond)
	}

	profile := strings.ToLower(strings.TrimSpace(req.Profile))
	cli.Exchange = func(ctx context.Context, addr string, reqBytes []byte, t1 time.Time) ([]byte, time.Time, error) {
		parsedReq, err := ntp.Unmarshal(reqBytes)
		if err != nil {
			return nil, time.Time{}, err
		}

		// True atomic UTC = client clock - localSkew (if local clock is behind by -85ms, true time is +85ms ahead!)
		trueAtT1 := t1.Add(-localSkew)
		jitter := time.Duration((step%4)*900) * time.Microsecond
		t2 := trueAtT1.Add(fwdDelay + jitter)
		t3 := t2.Add(400 * time.Microsecond)
		t4 := t1.Add(fwdDelay + revDelay + (2 * jitter) + 400*time.Microsecond)

		pkt := ntp.Packet{
			Leap:           0,
			Version:        4,
			Mode:           ntp.ModeServer,
			Stratum:        1,
			Poll:           4,
			Precision:      -24,
			RootDelayFixed: 65,
			RootDispFixed:  120,
			ReferenceID:    binary.BigEndian.Uint32([]byte("GPS\x00")),
			RefTime:        ntp.FromTime(trueAtT1.Add(-10 * time.Second)),
			OrgTime:        parsedReq.TxTime,
			RxTime:         ntp.FromTime(t2),
			TxTime:         ntp.FromTime(t3),
		}

		switch profile {
		case "kod-rate":
			pkt.Stratum = 0
			pkt.ReferenceID = binary.BigEndian.Uint32([]byte("RATE"))
		case "spoof-org":
			pkt.OrgTime.Seconds += 5
		case "era1-2038":
			futureT1 := time.Date(2038, 6, 1, 0, 0, 0, 0, time.UTC)
			t1 = futureT1
			reqFuture := ntp.NewClientRequest(futureT1)
			pkt.OrgTime = reqFuture.TxTime
		default:
			if strings.HasPrefix(addr, "time-b") {
				pkt.Stratum = 2
				pkt.ReferenceID = binary.BigEndian.Uint32([]byte{17, 253, 34, 125})
			}
		}

		return pkt.Marshal(), t4, nil
	}

	servers := []string{"time-a.nist.gov:123", "time-b.cloudflare.com:123"}
	if profile == "kod-rate" || profile == "spoof-org" {
		servers = []string{"rate-limited.pool.ntp.org:123"}
	}

	quorum, err := cli.QueryQuorum(context.Background(), servers)
	if err != nil {
		return Response{
			Error:    err.Error(),
			TraceLog: fmt.Sprintf("[RFC 5905 REJECTED] %v", err),
		}
	}

	var trace strings.Builder
	fmt.Fprintf(&trace, ";; Selected Filter Winner : %s (Stratum %d | Ref %s)\n",
		quorum.Best.Server, quorum.Best.Stratum, quorum.Best.Reference)
	fmt.Fprintf(&trace, ";; Measured Offset (theta): %+.3f ms\n", quorum.Best.OffsetMs)
	fmt.Fprintf(&trace, ";; Round-Trip Delay(delta): %.3f ms (Jitter: %.3f ms)\n", quorum.Best.RTTMs, quorum.JitterMs)
	fmt.Fprintf(&trace, ";; Corrected UTC Clock    : %s\n\n", quorum.Best.AdjustedTime.Format(time.RFC3339Nano))
	fmt.Fprintf(&trace, ";; All %d Quorum Samples:\n", len(quorum.Samples))
	for i, s := range quorum.Samples {
		fmt.Fprintf(&trace, "  [#%02d] %-28s stratum=%d ref=%-13s offset=%+8.3fms rtt=%6.3fms\n",
			i+1, s.Server, s.Stratum, s.Reference, s.OffsetMs, s.RTTMs)
	}
	fmt.Fprintf(&trace, "\n;; 48-Byte Wire Request (Hex): %s\n;; 48-Byte Wire Reply   (Hex): %s",
		quorum.RequestHex, quorum.ReplyHex)

	return Response{
		Quorum:   quorum,
		TraceLog: trace.String(),
	}
}

// RunCLI runs a scripted RFC 5905 clock-offset filter, path asymmetry, and Kiss-o'-Death demonstration.
func RunCLI(w io.Writer) error {
	eng := NewEngine()
	_, _ = fmt.Fprintln(w, "=== net-ntp-client RFC 5905 SNTPv4 Clock Filter & Wire Codec Demonstration ===")

	r1 := eng.Execute(Request{Profile: "stratum-quorum", LocalSkewMs: -84.5, ForwardDelayMs: 11, ReverseDelayMs: 11, SamplesPerHost: 3})
	_, _ = fmt.Fprintf(w, "\n--- 1. Multi-Server Stratum-1/2 Quorum (Local Clock -84.5ms Behind) ---\n%s\n", r1.TraceLog)

	r2 := eng.Execute(Request{Profile: "stratum-quorum", LocalSkewMs: -84.5, ForwardDelayMs: 35, ReverseDelayMs: 11, SamplesPerHost: 2})
	_, _ = fmt.Fprintf(w, "\n--- 2. Asymmetric Routing Delay Impact (+24ms Forward Asymmetry -> +12ms Bias) ---\n%s\n", r2.TraceLog)

	r3 := eng.Execute(Request{Profile: "kod-rate", SamplesPerHost: 1})
	_, _ = fmt.Fprintf(w, "\n--- 3. Stratum-0 Kiss-o'-Death (RATE) Detection ---\n%s\n", r3.TraceLog)

	return nil
}
