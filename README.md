# net-ntp-client

RFC 5905 SNTPv4 / NTPv4 network clock synchronization client and quorum filter in Go 1.27 implementing 48-byte binary wire packet serialization, 64-bit fixed-point timestamps with 2036 Era-1 rollover handling, Kiss-o'-Death (`KoD`) detection, origin-timestamp spoofing verification, and a Go WebAssembly playground.

## System Intention & Functional Specification

`net-ntp-client` measures local clock offset ($\theta$), network round-trip delay ($\delta$), and sample jitter against Stratum-1/2 reference time servers without altering kernel time directly:

- **Canonical 48-Byte RFC 5905 Wire Codec:** Packs and unpacks `LI` (2-bit), `VN` (3-bit), `Mode` (3-bit), `Stratum`, signed `Poll` and `Precision` log2 exponents, 16.16 fixed-point `RootDelay` and `RootDispersion`, 32-bit `ReferenceID`, and four 64-bit timestamps (`Ref`, `Org`, `Rx`, `Tx`).
- **Four-Timestamp Offset & Delay Estimation:** Computes local clock offset $\theta = \frac{(T_2 - T_1) + (T_3 - T_4)}{2}$ and network round-trip delay $\delta = (T_4 - T_1) - (T_3 - T_2)$ at sub-microsecond resolution while handling the February 2036 NTP Era-0 -> Era-1 32-bit wraparound (`MSB=0` convention per RFC 4330 / RFC 5905).
- **Protocol Hardening & Kiss-o'-Death Guards:** Verifies exact 64-bit `OrgTime == Req.TxTime` matching to reject off-path spoofed UDP packets, rejects Leap Indicator `3` (unsynchronized clock) and `Stratum > 15`, and decodes Stratum-0 ASCII Kiss-o'-Death codes (`RATE`, `DENY`, `RSTR`).
- **Minimum-Delay Quorum Clock Filter:** Collects multiple samples across one or more NTP pools and selects the lowest round-trip-delay sample (where queueing asymmetry is minimal), breaking ties by lowest stratum and reporting RMS sample jitter.

## Architecture & Data Flow

```text
  Server Pool (time.cloudflare.com:123, pool.ntp.org:123)
                            ^
                            | 48-Byte UDP (Mode 3 <-> Mode 4)
                            v
 +--------------------------------------------------------+
 |                     net-ntp-client                     |
 |                                                        |
 |  +--------------------+     +-----------------------+  |
 |  | ntp.Packet Codec   |---->| RFC 5905 Validator    |  |
 |  | - 64-bit Era 0/1   |     | - OrgTime == Req.Tx   |  |
 |  | - 16.16 Root Fixed |     | - Stratum 0 KoD Guard |  |
 |  +--------------------+     | - LI != 3 Check       |  |
 |                             +-----------+-----------+  |
 |                                         |              |
 |                                         v              |
 |                             +-----------------------+  |
 |                             | Quorum Clock Filter   |  |
 |                             | - Min Delay Selection |  |
 |                             | - Offset (theta) & RMS|  |
 |                             +-----------------------+  |
 +--------------------------------------------------------+
```

## Module Responsibilities

| Module / File | Responsibility |
| :--- | :--- |
| `cmd/net-ntp-client/main.go` | CLI flag parsing (`-servers`, `-samples`, `-timeout`, `-json`, `-demo`) and human/JSON synchronization output. |
| `internal/ntp/wire.go` | 48-byte RFC 5905 binary packet serializer/deserializer, 64-bit fixed-point `Timestamp` Era-0/Era-1 conversion, and Stratum-0/1 ASCII vs. IPv4 `ReferenceID` formatting. |
| `internal/ntp/client.go` | 4-timestamp offset/delay evaluator, anti-spoofing and `KoD` checks, UDP socket exchanger, and multi-server minimum-delay quorum filter. |
| `internal/demo/demo.go` | Programmable clock-skew, asymmetric path delay, and `KoD` simulation engine driving `ntp.Packet` wire packets for `make demo` and WASM. |
| `cmd/wasm-demo/main.go` | `GOOS=js GOARCH=wasm` bridge exporting interactive SNTPv4 synchronization runs to `web/`. |
| `internal/ntp/client_test.go` | Era-1 2038 rollover tests, exact offset/delay verification, `OrgTime` spoofing rejection, `RATE` KoD tests, and live loopback UDP server tests. |

## Design Decisions & Trade-offs

- **RFC 4330 / 5905 MSB Era-1 Disambiguation:** Because 32-bit unsigned seconds since `1900-01-01` wrap around on `2036-02-07T06:28:16Z`, treating `Seconds` with bit 31 set (`>= 0x80000000`) as Era 0 (`1968..2036`) and bit 31 cleared (`< 0x80000000`) as Era 1 (`2036..2104`) extends unambiguous timestamp representation well into the 22nd century.
- **Minimum-Delay Filtering vs. Simple Mean Averaging:** Queueing spikes on asymmetric internet links inflate one-way latency unevenly, biasing $\theta$ by half the asymmetry. Selecting the sample with the smallest round-trip delay $\delta$ approximates the unqueued propagation floor far more accurately than averaging noisy samples.
- **Exact Wire `OrgTime` Equality:** Comparing the raw 64-bit `(Seconds, Fraction)` struct fields rather than converted `time.Time` nanoseconds avoids 1-nanosecond rounding mismatches during anti-spoofing validation.

## Time & Space Complexity

*Note: Complexity reflects $S$ configured NTP servers queried $K$ times each ($N = S \cdot K$ total samples).*

| Operation | Time Complexity | Space Complexity |
| :--- | :--- | :--- |
| 48-Byte Wire `Marshal` / `Unmarshal` | $O(1)$ | $O(1)$ (48-byte buffer) |
| Single 4-Timestamp Evaluation | $O(1)$ | $O(1)$ |
| Quorum Filter & Jitter Computation | $O(N \log N)$ sort across $N$ samples | $O(N)$ sample slice |

## Edge Cases Handled

- **2036 NTP 32-Bit Epoch Wraparound:** Round-trips post-2036 timestamps (e.g., `2038-05-19`) within sub-microsecond precision without integer overflow or 136-year backward jumps.
- **Stratum-0 Kiss-o'-Death (`RATE` / `DENY`):** Surfaces the 4-character ASCII backoff reason cleanly rather than treating Stratum 0 as a high-precision clock.
- **Negative Delay Clamping Under Sub-Tick Fast Replies:** Clamps $\delta < 0$ caused by coarse server clock quantization to `0` while preserving signed $\theta$ polarity.
- **Bare Hostname CLI Targets:** Appends default UDP port `:123` automatically when callers omit an explicit port.

## Usage & Verification Commands

```bash
# Run formatting check, static analysis, and race-detector test suite
make lint
make test

# Run self-contained local CLI clock-filter, asymmetry & KoD walkthrough
make demo

# Build standalone binary and static GitHub Pages WASM playground (./dist)
make build
make build-pages

# Query public Stratum-1/2 NTP pools with 4-sample minimum-delay filtering
./bin/net-ntp-client -servers "time.cloudflare.com:123,pool.ntp.org:123" -samples 4
./bin/net-ntp-client -json time.google.com
```

## Key Engineering Learnings

- **Path Asymmetry Sensitivity:** Because NTP's offset equation $\theta = \frac{(T_2 - T_1) + (T_3 - T_4)}{2}$ assumes symmetric forward and reverse transit times, a $+24\text{ ms}$ forward routing detour introduces an unavoidable $+12\text{ ms}$ clock offset bias even with Stratum-1 GPS servers.
- **Stratum-Dependent `ReferenceID` Semantics:** Bytes `12..15` carry an ASCII reference clock tag (`GPS`, `PPS`, `GAL`) for Stratum 0/1 servers, but encode an upstream IPv4 reference address (or MD5 hash of IPv6) for Stratum 2..15 secondary servers.
