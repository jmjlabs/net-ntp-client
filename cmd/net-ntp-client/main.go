package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/jmjlabs/net-ntp-client/internal/demo"
	"github.com/jmjlabs/net-ntp-client/internal/ntp"
)

func main() {
	runDemo := flag.Bool("demo", false, "run self-contained RFC 5905 clock synchronization walkthrough and exit")
	serversCSV := flag.String("servers", "time.cloudflare.com:123,pool.ntp.org:123", "comma-separated NTPv4 server host[:port] targets")
	samples := flag.Int("samples", 4, "measurements per server for minimum-delay clock filtering")
	timeout := flag.Duration("timeout", 3*time.Second, "per-packet UDP exchange timeout")
	jsonOut := flag.Bool("json", false, "emit structured JSON quorum report")
	flag.Parse()

	if *runDemo {
		if err := demo.RunCLI(os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}

	var servers []string
	for _, item := range strings.Split(*serversCSV, ",") {
		if s := strings.TrimSpace(item); s != "" {
			servers = append(servers, s)
		}
	}
	if flag.NArg() > 0 {
		servers = flag.Args()
	}

	cli := ntp.NewClient(*timeout, *samples)
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()

	res, err := cli.QueryQuorum(ctx, servers)
	if err != nil {
		fmt.Fprintf(os.Stderr, "net-ntp-client: %v\n", err)
		os.Exit(1)
	}

	if *jsonOut {
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		_ = enc.Encode(res)
		return
	}

	fmt.Printf("Selected Reference : %s (Stratum %d, RefID %s)\n", res.Best.Server, res.Best.Stratum, res.Best.Reference)
	fmt.Printf("Clock Offset       : %+.3f ms\n", res.Best.OffsetMs)
	fmt.Printf("Round-Trip Delay   : %.3f ms (Jitter: %.3f ms)\n", res.Best.RTTMs, res.JitterMs)
	fmt.Printf("Adjusted UTC Time  : %s\n", res.Best.AdjustedTime.Format(time.RFC3339Nano))
}
