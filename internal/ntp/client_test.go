package ntp_test

import (
	"context"
	"encoding/binary"
	"math"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/jmjlabs/net-ntp-client/internal/ntp"
)

func TestTimestampEra0AndEra1Rollover(t *testing.T) {
	cases := []time.Time{
		time.Date(2026, 12, 22, 10, 10, 0, 250_000_000, time.UTC),
		time.Date(2038, 5, 19, 3, 14, 8, 500_000_000, time.UTC),
	}
	for _, want := range cases {
		ts := ntp.FromTime(want)
		got := ts.ToTime()
		diff := got.Sub(want)
		if diff < -time.Microsecond || diff > time.Microsecond {
			t.Fatalf("timestamp roundtrip drift too large for %v: got %v (diff=%v)", want, got, diff)
		}
	}
}

func TestOffsetDelaySpoofingAndKissOfDeath(t *testing.T) {
	// True UTC is +120ms ahead of local client clock, symmetric one-way network latency is 15ms (RTT = 30ms).
	t1 := time.Date(2026, 12, 22, 10, 0, 0, 0, time.UTC)
	trueT1 := t1.Add(120 * time.Millisecond)
	t2 := trueT1.Add(15 * time.Millisecond)
	t3 := t2.Add(2 * time.Millisecond) // 2ms server processing time
	t4 := t1.Add(32 * time.Millisecond)

	req := ntp.NewClientRequest(t1)
	resp := ntp.Packet{
		Leap:        0,
		Version:     4,
		Mode:        ntp.ModeServer,
		Stratum:     1,
		ReferenceID: binary.BigEndian.Uint32([]byte("GPS\x00")),
		RefTime:     ntp.FromTime(trueT1),
		OrgTime:     req.TxTime,
		RxTime:      ntp.FromTime(t2),
		TxTime:      ntp.FromTime(t3),
	}

	rawResp := resp.Marshal()
	decoded, err := ntp.Unmarshal(rawResp)
	if err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}

	sample, err := ntp.EvaluateExchange("time.jmjlabs.io:123", req, decoded, t1, t4)
	if err != nil {
		t.Fatalf("EvaluateExchange: %v", err)
	}
	if sample.Reference != "GPS" {
		t.Fatalf("expected reference GPS, got %q", sample.Reference)
	}
	if math.Abs(sample.OffsetMs-120.0) > 0.1 || math.Abs(sample.RTTMs-30.0) > 0.1 {
		t.Fatalf("expected offset ~120ms and RTT ~30ms, got offset=%.3f rtt=%.3f", sample.OffsetMs, sample.RTTMs)
	}

	// Spoofing guard: mismatched OrgTime must fail
	spoofed := decoded
	spoofed.OrgTime.Seconds++
	if _, sErr := ntp.EvaluateExchange("time.jmjlabs.io:123", req, spoofed, t1, t4); sErr == nil {
		t.Fatal("expected originate timestamp mismatch error")
	}

	// Stratum-0 Kiss-o'-Death ("RATE") must be surfaced explicitly
	kod := decoded
	kod.Stratum = 0
	kod.ReferenceID = binary.BigEndian.Uint32([]byte("RATE"))
	_, kErr := ntp.EvaluateExchange("time.jmjlabs.io:123", req, kod, t1, t4)
	if kErr == nil || !strings.Contains(kErr.Error(), "RATE") {
		t.Fatalf("expected RATE Kiss-o'-Death error, got %v", kErr)
	}
}

func TestLiveUDPServerAndQuorumMinimumDelayFilter(t *testing.T) {
	pc, err := net.ListenPacket("udp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("ListenPacket: %v", err)
	}
	defer pc.Close()

	const injectedOffset = -45 * time.Millisecond
	go func() {
		buf := make([]byte, 128)
		for {
			n, peer, rErr := pc.ReadFrom(buf)
			if rErr != nil {
				return
			}
			req, uErr := ntp.Unmarshal(buf[:n])
			if uErr != nil {
				continue
			}
			srvNow := time.Now().UTC().Add(injectedOffset)
			rep := ntp.Packet{
				Leap:        0,
				Version:     4,
				Mode:        ntp.ModeServer,
				Stratum:     2,
				Poll:        4,
				Precision:   -20,
				ReferenceID: binary.BigEndian.Uint32([]byte{192, 0, 2, 1}),
				RefTime:     ntp.FromTime(srvNow.Add(-time.Minute)),
				OrgTime:     req.TxTime,
				RxTime:      ntp.FromTime(srvNow),
				TxTime:      ntp.FromTime(srvNow.Add(200 * time.Microsecond)),
			}
			_, _ = pc.WriteTo(rep.Marshal(), peer)
		}
	}()

	cli := ntp.NewClient(2*time.Second, 3)
	res, err := cli.QueryQuorum(context.Background(), []string{pc.LocalAddr().String()})
	if err != nil {
		t.Fatalf("QueryQuorum: %v", err)
	}
	if len(res.Samples) != 3 || res.Best.Reference != "192.0.2.1" {
		t.Fatalf("unexpected quorum result: %+v", res)
	}
	if res.Best.OffsetMs > -10.0 || res.Best.OffsetMs < -90.0 {
		t.Fatalf("expected measured offset near -45ms, got %.3fms", res.Best.OffsetMs)
	}
}
