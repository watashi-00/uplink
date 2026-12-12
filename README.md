# uplink

**End-to-end internet validation with a live terminal dashboard.**

`uplink` answers a simple question — *does this connection actually work?* — by
walking the full path from your network interface to real HTTPS payloads. It
measures the local link, DNS resolvers, latency and loss, TCP/TLS reachability,
HTTP and captive portals, IPv6, download/upload speed, and bufferbloat. It then
scores every stage and tells you where the connection breaks.

Runs as a single self-contained binary on **Windows, macOS, and Linux**.
No admin rights, no raw sockets, no packet capture, no runtime dependencies.

```
  ██╗   ██╗██████╗ ██╗     ██╗███╗   ██╗██╗  ██╗
  ██║   ██║██╔══██╗██║     ██║████╗  ██║██║ ██╔╝
  ██║   ██║██████╔╝██║     ██║██╔██╗ ██║█████╔╝
  ██║   ██║██╔═══╝ ██║     ██║██║╚██╗██║██╔═██╗
  ╚██████╔╝██║     ███████╗██║██║ ╚████║██║  ██╗
   ╚═════╝ ╚═╝     ╚══════╝╚═╝╚═╝  ╚═══╝╚═╝  ╚═╝
```

![uplink dashboard](docs/preview.jpg)

*The live dashboard at 120×40: streamed check states, an animated score, and a
per-stage detail pane with metrics, sparklines, and findings.*

## Quick start

```console
# Run from source
go run ./cmd/uplink

# Or build once and keep the binary
go build -o uplink ./cmd/uplink
./uplink
```

Run it without flags to open the interactive dashboard. For scripts, CI, or
remote shells use `--plain` or `--json`:

```console
uplink --quick                 # fast pass, small transfers
uplink --plain                 # styled report without the dashboard
uplink --json > report.json    # machine-readable report
uplink --save report.json      # dashboard or plain mode, write JSON at the end
```

## What it checks

| Check | Category | Weight | What is measured |
| --- | --- | ---: | --- |
| Local link | Link | – | Interface, local address, default gateway, MTU, IPv6 presence |
| DNS resolution | Names | 15 | System resolver vs. 1.1.1.1 / 8.8.8.8 / 9.9.9.9 across real domains |
| Latency & jitter | Quality | 20 | TCP handshake RTT to Cloudflare, Google, and Quad9; loss, jitter, p95 |
| TCP reachability | Network | 15 | Port 443 handshakes with four independent providers |
| TLS handshake | Transport | 10 | Certificate chain, expiry, negotiated TLS version and cipher |
| HTTP & portal | Web | 10 | End-to-end HTTPS request, public egress IP, captive-portal detection |
| IPv6 | Network | – | Global IPv6 address and actual end-to-end reachability |
| Download | Speed | 15 | Sustained download throughput and time to first byte |
| Upload | Speed | 10 | Sustained upload throughput |
| Bufferbloat | Quality | 5 | Latency increase while the link is saturated |

Checks run **one at a time** so measurements do not compete with each other.
The last two speed checks are sequenced around the bufferbloat probe.

## Profiles

| Profile | Flag | Latency probes | Download | Upload | Typical time |
| --- | --- | ---: | ---: | ---: | ---: |
| Quick | `--quick` | 8 per target | 8 MB | 2 MB | ~5–15 s |
| Standard | *(default)* | 20 per target | 25 MB | 5 MB | ~10–30 s |
| Full | `--full` | 40 per target | 75 MB | 10 MB | ~30–90 s |

Anything can be overridden:

```console
uplink --samples 50 --timeout 8s --download-mb 100 --upload-mb 20
uplink --quick --save quick.json
uplink --no-color --plain
```

| Flag | Description |
| --- | --- |
| `--quick`, `--full` | Select a depth profile (mutually exclusive) |
| `--samples N` | Latency probes per target, 2–200 |
| `--timeout D` | Timeout per network operation, e.g. `5s` |
| `--download-mb N` | Download payload size, max 500 MB |
| `--upload-mb N` | Upload payload size, max 200 MB |
| `--plain` | Disable the interactive dashboard |
| `--json` | Print the full report as JSON and exit |
| `--save PATH` | Write the JSON report to a file when the run ends |
| `--no-color` | Disable ANSI colors (also honors `NO_COLOR`) |

The dashboard opens only when both stdin and stdout are terminals. Piping
output, running in CI, or redirecting to a file automatically selects plain
mode, so scripts never hang waiting for a key press.

## Interactive dashboard

The dashboard is built with the Charm stack (Bubble Tea, Lip Gloss, Bubbles),
the same family of libraries behind the OpenCode CLI.

```
┌ CHECKS ──────────────────────┐ ┌ OVERVIEW ────────────────────────────┐
│  ◈  Overview           A+ 98 │ │  █████  █████  █████  █████  █████   │
│  ✓  Local link               │ │  █   █  █   █      █  █      █   █   │
│  ✓  DNS resolution        100│ │  █████  █████  █████  █████  █████   │
│  ✓  Latency & jitter      100│ │  █     █   █      █      █      █   │
│  ›  TCP reachability     100 │ │  █████  █████  █████  █████  █████   │
│  ✓  TLS handshake         100│ │                                      │
│  ...                         │ │  SCORE / 100   GRADE A+              │
└──────────────────────────────┘ └──────────────────────────────────────┘
```

* Animated gradient header and spinner on the active stage
* Live score that converges as stages complete
* Per-check detail pane: metrics, gradient score meter, latency sparkline, findings
* Follow mode keeps the current check selected; navigating disables it
* Responsive: two columns on wide terminals, stacked on narrow ones, and a
  compact fallback for tiny windows
* Light and dark palette detection via `lipgloss.HasDarkBackground()`

| Key | Action |
| --- | --- |
| `↑` `↓` / `j` `k` | Move between checks |
| `tab` / `shift+tab` | Next / previous check |
| `pgup` `pgdn` / `ctrl+u` `ctrl+d` | Jump four checks |
| `home` / `end` | Overview / last check |
| `s` | Save the JSON report in the current directory |
| `r` | Run the validation again |
| `?` | Toggle the help overlay |
| `q` / `ctrl+c` | Quit immediately (partial results are discarded) |

## Scoring

Each weighted check produces a 0–100 score, then the final score is the
weighted average of completed checks:

```
DNS 15 · latency 20 · TCP 15 · TLS 10 · web 10 · download 15 · upload 10 · bufferbloat 5
```

| Grade | Score |
| --- | ---: |
| A+ | 95–100 |
| A | 90–94 |
| A- | 85–89 |
| B+ | 80–84 |
| B | 75–79 |
| B- | 70–74 |
| C+ | 65–69 |
| C | 60–64 |
| D | 50–59 |
| F | below 50 |

Local link and IPv6 are reported but not weighted, so a network without IPv6
is not punished. If a check is skipped (for example, no IPv6 address), it is
excluded from the average instead of scored as zero.

Statuses:

* `PASS` — healthy
* `WARN` — works, but with a finding worth reading
* `FAIL` — unavailable or below a hard threshold
* `SKIP` — not applicable (for example, no IPv6 address) or interrupted

## Exit codes

| Code | Meaning |
| --- | --- |
| `0` | Completed with no failures |
| `1` | Completed, but at least one check failed |
| `2` | Invalid flags or an execution error |

`WARN` does not set the exit code; inspect the JSON if you need warnings in CI.
An interrupted dashboard run also exits `0` because no verdict was produced.

## JSON report

```json
{
  "schema": 1,
  "version": "0.1.0",
  "generated_by": "uplink",
  "started_at": "2026-12-12T12:40:04Z",
  "finished_at": "2026-12-12T12:40:14Z",
  "duration_ms": 9703,
  "host": { "hostname": "laptop", "os": "windows", "arch": "amd64" },
  "network": {
    "interface": "Wi-Fi",
    "local_ip": "192.168.1.10",
    "gateway": "192.168.1.1",
    "mtu": 1500,
    "public_ip": "203.0.113.7",
    "country": "BR",
    "colo": "GRU",
    "ipv6": true
  },
  "results": [
    {
      "id": "dns",
      "title": "DNS resolution",
      "category": "Names",
      "status": "pass",
      "score": 100,
      "message": "System resolver 10.3 ms average · Quad9 fastest.",
      "metrics": [
        { "label": "System", "value": "10.3 ms avg · 6/6 ok", "hint": "max 35.4 ms · score 100" }
      ],
      "duration_ns": 421000000
    }
  ],
  "summary": {
    "score": 98.1,
    "grade": "A+",
    "verdict": "Your internet connection is healthy end to end.",
    "pass": 10,
    "warn": 0,
    "fail": 0,
    "skip": 0,
    "issues": []
  }
}
```

The schema is intentionally stable and flat. `samples` contains raw RTT or
latency values in milliseconds where they are useful for charting.

## How it works

```
cmd/uplink/        CLI: flags, TTY detection, dispatch, exit codes
internal/config/   Profile presets and flag validation
internal/check/    Portable measurement engine
  local.go         Interface, local IP, gateway, MTU, IPv6 discovery
  dns.go           Resolver benchmark and best-server hint
  latency.go       TCP RTT sampler with loss/jitter/p95
  reach.go         TCP and verifiable TLS reachability
  web.go           Captive-portal probes and public egress trace
  speed.go         Download/upload throughput and loaded latency
  stats.go         Summaries and score curves
  run.go           Orchestration, scoring, grade, verdict
internal/tui/      Bubble Tea dashboard (theme, model, views)
internal/render/   Styled plain-text and JSON reports
```

### Design decisions

* **TCP RTT instead of ICMP.** Raw ICMP sockets require privileges and are
  often filtered. A TCP handshake to port 443 measures the same path without
  administrator rights and works through NAT.
* **Real payloads, not just pings.** The download and upload checks stream
  actual bytes, and TLS/HTTP checks validate certificates and content, so a
  captive portal or middlebox cannot fake success.
* **No hidden background traffic.** Every byte is measured and every endpoint
  is named in the report. Endpoints are Cloudflare, Google, GitHub, Microsoft,
  Quad9, and OVH/Tele2 as fallbacks.
* **Failures explain themselves.** Each result includes metrics, a message,
  and zero or more findings with an actionable hint.

## Development

Requires Go 1.27+.

```console
make test        # go test ./...
make vet         # go vet ./...
make build       # bin/uplink for the current OS
make install     # go install ./cmd/uplink
make snapshot    # local GoReleaser snapshot
```

Without make:

```console
go fmt ./...
go vet ./...
go test ./...
go build -o uplink ./cmd/uplink
```

Version metadata is injected at build time:

```console
go build -ldflags "-X main.version=0.1.0 -X uplink/internal/check.Version=0.1.0" ./cmd/uplink
```

### Tests

The suite covers statistics and scoring bounds, grade thresholds, weighted
aggregation, trace parsing, portal classification, profile validation, and a
TUI layout smoke test that renders every check selection at eight terminal
sizes, asserting no line exceeds the width or height.

## Limitations

* Speed results depend on the selected public endpoint and the path to it;
  they are indicative, not a certified measurement.
* The bufferbloat figure is an approximation based on TCP RTT while the
  download stage saturates the link. If the transfer finishes too quickly,
  `uplink` runs a short dedicated load phase to collect more samples.
* Captive-portal detection relies on well-known 204 endpoints. A portal that
  returns a valid empty response cannot be distinguished from a clean network.
* IPv6 is measured but not scored, since IPv4-only networks are still common.
* Transferring 25–75 MB consumes metered data. Use `--quick` on mobile links.

## License

MIT — see [LICENSE](LICENSE).
