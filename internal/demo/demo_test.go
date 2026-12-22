package demo

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestNTPDemoEngine(t *testing.T) {
	eng := NewEngine()
	raw := eng.DispatchJSON(`{"profile":"stratum-quorum","local_skew_ms":-75,"forward_delay_ms":10,"reverse_delay_ms":10,"samples_per_host":3}`)
	var res Response
	if err := json.Unmarshal([]byte(raw), &res); err != nil {
		t.Fatalf("Unmarshal: %v", err)
	}
	if res.Quorum == nil || math.Abs(res.Quorum.Best.OffsetMs-75.0) > 1.0 {
		t.Fatalf("expected measured offset +75ms to correct -75ms local skew, got %+v", res.Quorum)
	}

	var buf bytes.Buffer
	if err := RunCLI(&buf); err != nil {
		t.Fatalf("RunCLI: %v", err)
	}
	if !strings.Contains(buf.String(), "Kiss-o'-Death (RATE)") {
		t.Fatalf("expected RATE KoD section in CLI walkthrough")
	}
}
