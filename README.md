# uplink

**End-to-end internet validation with a live terminal dashboard.**

[![CI](https://github.com/watashi-00/uplink/actions/workflows/ci.yml/badge.svg)](https://github.com/watashi-00/uplink/actions/workflows/ci.yml)
[![Release](https://img.shields.io/github/v/release/watashi-00/uplink)](https://github.com/watashi-00/uplink/releases)
[![Go](https://img.shields.io/github/go-mod/go-version/watashi-00/uplink)](go.mod)
[![License](https://img.shields.io/github/license/watashi-00/uplink)](LICENSE)

`uplink` answers a simple question — *does this connection actually work?* — by
walking the full path from your network interface to real HTTPS payloads. It
measures the local link and Wi-Fi association, the first-hop gateway, DNS
resolvers, latency and loss, TCP/TLS reachability, HTTP and captive portals,
IPv6, download/upload speed, bufferbloat, wireless link stability, and the
hop-by-hop route with path MTU. It then
scores every stage, attributes failures to the most likely layer, and can watch
a flaky connection over time or diff two saved reports.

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
uplink --watch 30m --interval 5s --save soak.json   # long-running stability watch
uplink compare before.json after.json               # diff two saved reports
uplink completion zsh > ~/.zsh/completions/_uplink  # shell completion (bash, zsh, fish, powershell)
```

## What it checks

| Check | Category | Weight | What is measured |
| --- | --- | ---: | --- |
| Local link | Link | – | Interface on the default route, local address, gateway, MTU, IPv6 presence, multiple default routes |
| Wi-Fi link | Link | – | SSID, BSSID, band, channel/width, RSSI/SNR, PHY rate, security, nearby networks on the same channel |
| DNS resolution | Names | 15 | System resolver vs. 1.1.1.1 / 1.0.0.1 / 8.8.8.8 / 9.9.9.9 across real domains; flags slow or router DNS |
| Latency & jitter | Quality | 20 | TCP handshake RTT to Cloudflare, Google, and Quad9; first-hop gateway probe; loss, jitter, p95 |
| TCP reachability | Network | 15 | Port 443 handshakes with four independent providers |
| TLS handshake | Transport | 10 | Certificate chain, expiry, negotiated TLS version and cipher; connect and handshake timed separately |
| HTTP & portal | Web | 10 | End-to-end HTTPS request, public egress IP, captive-portal detection |
| IPv6 | Network | – | Global IPv6 on the default-route interface, actual reachability, TCP RTT compared with IPv4 |
| Download | Speed | 15 | Sustained download throughput and time to first byte |
| Upload | Speed | 10 | Sustained upload throughput |
| Bufferbloat | Quality | 5 | Latency increase under download **and** upload saturation |
| Link stability | Stability | – | Background 1 s monitor: band switches, roaming, channel changes, correlated latency spikes, adapter errors, WLAN events |
| Route & path | Network | – | System `traceroute`/`tracert` to 1.1.1.1 (hop count, silent hops, where probe loss starts) and path MTU via binary search with DF pings |

Checks run **one at a time** so measurements do not compete with each other.
The background link monitor keeps sampling the first hop and the wireless
association throughout the whole run, including during the speed tests.
The route trace runs last, after all measurement checks, because TTL probes and
ICMP replies would otherwise disturb DNS and latency samples; `--quick` skips
the hop trace (which costs about a second per hop on Windows) and still
measures the path MTU.

## Wi-Fi, first hop, and likely cause

On a wireless path `uplink` reads the active link from `netsh wlan` (Windows),
`airport`/`system_profiler` (macOS) or `iw`/`/proc/net/wireless` (Linux). If the
active route is wired, the Wi-Fi check is skipped, not failed.

The gateway is probed directly: ICMP through the system `ping` first, falling
back to a TCP handshake to a closed port when ICMP is filtered. That separates
two failures that look identical from the outside:

* **Gateway healthy, public targets unhealthy** → the operator path is at fault.
* **Gateway lossy or jittery** → the local link or router is at fault.

The summary carries a `cause` (`healthy`, `wireless-link`, `local-network`,
`dns`, `isp-path`, `unknown`) together with two to four `evidence` lines, so you
do not have to interpret raw numbers yourself. Typical evidence:

* weak signal or 2.4 GHz-only association;
* a band switch (band steering ping-pong between 5 GHz and 2.4 GHz) or roaming
  between access points, plus the largest latency spike within 5 s of it;
* channel changes (DFS radar or auto-channel), adapter errors/discards;
* Windows WLAN-AutoConfig events 8003/8002 (association) and 11010 (roaming)
  logged during the run window;
* gateway loss/jitter versus clean public latency.

## Soak mode

```console
uplink --watch 30m --interval 5s --save soak.json
```

Every interval, `uplink` sends two TCP handshake probes (Cloudflare, Google), a
DNS lookup for a rotating domain through the system resolver, and one TCP
handshake to `cloudflare.com:443`. The report adds a `soak` object with:

* round/interval/duration and the raw sample timeline (`at_ms`, `latency_ms`,
  `loss_pct`, `health score`);
* total probe loss and DNS/TCP failure counts;
* the **worst 60 second window** (start offset, average latency, loss), chosen
  by the lowest mean health score of any full window.

Soak mode always runs in plain or JSON mode (no dashboard), prints progress to
stderr, and stops cleanly on Ctrl+C while still writing the summary. Any failed
result still yields exit code `1`.

## Comparing reports

```console
uplink --quick --save baseline.json
# ... change something ...
uplink --quick --save current.json
uplink compare baseline.json current.json
uplink compare --json baseline.json current.json > diff.json
```

`compare` diffs checks by id: status transitions (`PASS ↓ WARN (regressed)`),
score deltas, changed/added/removed metrics, and context such as public IP,
Wi-Fi link, gateway probe, link events, and soak statistics.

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
| `--watch DURATION` | Soak mode: keep probing for this long (for example `30m`) |
| `--interval DURATION` | Pause between soak rounds (default `5s`, minimum `200ms`) |
| `--trace` | Force the hop-by-hop route trace (default: on except in `--quick`) |
| `--no-trace` | Skip the hop-by-hop route trace; path MTU is still measured |

`uplink compare [--json] BEFORE.json AFTER.json` and `uplink version` are
subcommands.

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

Local link, Wi-Fi link, IPv6, link stability and route & path are reported but
not weighted, so a network without IPv6 — or a wired one — is not punished. If a check is
skipped (for example, no IPv6 address), it is excluded from the average instead
of scored as zero.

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
    "ipv6": true,
    "wifi": {
      "ssid": "HomeNet",
      "bssid": "a4:2b:8c:11:22:33",
      "state": "connected",
      "band": "5 GHz",
      "channel": 149,
      "rssi_dbm": -58,
      "phy_rate_mbps": 1201,
      "default_route": true
    }
  },
  "gateway": {
    "address": "192.168.1.1",
    "source": "icmp",
    "stats": { "sent": 3, "received": 3, "loss_pct": 0, "avg_ms": 2.1, "jitter_ms": 0.6 }
  },
  "stability": [
    { "at_ms": 4200, "kind": "band", "from": "5 GHz", "to": "2.4 GHz" }
  ],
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
    "cause": "healthy",
    "evidence": ["Gateway 192.168.1.1: 0% loss, 2.1 ms avg, 0.6 ms jitter (icmp)"],
    "pass": 13,
    "warn": 0,
    "fail": 0,
    "skip": 0,
    "issues": []
  }
}
```

The schema is intentionally stable and flat. `samples` contains raw RTT or
latency values in milliseconds where they are useful for charting. Optional
fields (`wifi`, `gateway`, `stability`, `soak`, `evidence`) are omitted when
empty. A soak report adds a top-level `soak` object with the aggregated
statistics and sample timeline described above.

## How it works

```
cmd/uplink/        CLI: flags, TTY detection, dispatch, exit codes
internal/config/   Profile presets and flag validation
internal/check/    Portable measurement engine
  platform.go      Default routes, system resolvers, adapter counters, gateway probe
  local.go         Interface, local IP, gateway, MTU, IPv6 discovery
  wifi.go          Cross-platform Wi-Fi parsing (netsh, airport, iw, /proc)
  monitor.go       Background 1 s link monitor and transition detection
  dns.go           Resolver benchmark and best-server hint
  latency.go       TCP RTT sampler with loss/jitter/p95
  reach.go         TCP and verifiable TLS reachability
  web.go           Captive-portal probes and public egress trace
  speed.go         Download/upload throughput and loaded latency
  stability.go     Link stability verdict from the monitor and OS event logs
  route.go         Traceroute/tracert parsing, loss localisation, DF-ping PMTU
  soak.go          Long-running stability watch and worst-window analysis
  stats.go         Summaries and score curves
  run.go           Orchestration, scoring, diagnosis, grade, verdict
internal/tui/      Bubble Tea dashboard (theme, model, views)
internal/render/   Styled plain-text and JSON reports, compare diff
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

Pushing a `v*` tag runs `.github/workflows/release.yml`, tests the tree and
publishes GoReleaser archives (Linux/macOS amd64+arm64, Windows amd64) with
checksums. Dependabot keeps Go modules and GitHub Actions current.
`.github/workflows/smoke.yml` runs a non-blocking live quick probe on macOS,
Linux and Windows weekly or on demand and uploads the text/JSON reports as
artifacts, so real runtime regressions on each OS are visible over time.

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
aggregation, trace parsing, portal classification, profile validation, cause
attribution, soak aggregation and worst-window selection, report comparison,
traceroute/tracert parsing with localized fixtures, loss-prefix analysis,
PMTU result interpretation, and a TUI layout smoke test that renders every check selection at eight terminal
sizes, asserting no line exceeds the width or height. CI also runs the suite
with the race detector on Linux.

Parser output is tested against golden fixtures for localized `netsh wlan`
(en-US, pt-BR, fr-FR, de-DE), Windows `route print`, macOS `netstat`/`airport`/
`system_profiler`, Linux `ip route`/`iw`/`/proc/net/wireless`, localized
`ping` output, and Windows/Unix `tracert`/`traceroute` output. When reporting
a parser bug, attach the raw command output.

## Limitations

* Speed results depend on the selected public endpoint and the path to it;
  they are indicative, not a certified measurement.
* The bufferbloat figure is an approximation based on TCP RTT while the
  download stage saturates the link. If the transfer finishes too quickly,
  `uplink` runs a short dedicated load phase to collect more samples.
* Captive-portal detection relies on well-known 204 endpoints. A portal that
  returns a valid empty response cannot be distinguished from a clean network.
* IPv6 is measured but not scored, since IPv4-only networks are still common.
  Only addresses on the interface that carries the IPv4 default route are
  considered, so WSL/Hyper-V/VPN adapters cannot fake IPv6 support.
* Wi-Fi details, the gateway probe, adapter counters and WLAN events rely on
  built-in platform tools (`netsh`, PowerShell, `airport`, `system_profiler`,
  `iw`, `ping`). Where a tool is missing or localized unexpectedly, the check
  degrades to skipped or partial metrics rather than failing the run.
* First-hop ICMP uses the system `ping` with a short timeout; if it is blocked,
  a TCP probe to a closed port is used and reported as the probe source.
* The route & path check and the path MTU search rely on the system
  `traceroute`/`tracert` and `ping` tools (`-f`/`-D`/`-M do` DF flag). Where the
  tool is missing or ICMP is filtered, the hop trace or MTU is reported as not
  measured rather than failing the run; a low path MTU or loss that reaches
  the destination produces a `WARN` with the hop where the loss starts.
* Soak mode is plain/JSON only and keeps its sample timeline bounded (2000
  points) so long watches do not grow the report without limit.
* Transferring 25–75 MB consumes metered data. Use `--quick` on mobile links.

## License

MIT — see [LICENSE](LICENSE).
