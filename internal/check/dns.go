package check

import (
	"context"
	"fmt"
	"net"
	"sort"
	"time"
)

type dnsServerResult struct {
	Server  string
	Label   string
	Samples []float64
	Errors  int
	Queries int
	Stats   Stats
	Score   float64
}

func resolverLabel(server string) string {
	switch server {
	case "system":
		return "System"
	case "1.1.1.1", "1.0.0.1", "2606:4700:4700::1111":
		return "Cloudflare"
	case "8.8.8.8", "8.8.4.4":
		return "Google"
	case "9.9.9.9", "149.112.112.112":
		return "Quad9"
	case "208.67.222.222", "208.67.220.220":
		return "OpenDNS"
	default:
		return server
	}
}

func resolverFor(server string, timeout time.Duration) *net.Resolver {
	if server == "system" {
		return net.DefaultResolver
	}
	dialer := &net.Dialer{Timeout: timeout}
	return &net.Resolver{
		PreferGo: true,
		Dial: func(ctx context.Context, network, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, network, net.JoinHostPort(server, "53"))
		},
	}
}

func dnsScore(avg float64, failures, total int) float64 {
	if total == 0 || failures >= total {
		return 0
	}
	var score float64
	switch {
	case avg <= 20:
		score = 100
	case avg <= 40:
		score = 100 - (avg-20)*0.5 // 100 -> 90
	case avg <= 80:
		score = 90 - (avg-40)*0.25 // 90 -> 80
	case avg <= 150:
		score = 80 - (avg-80)*0.28 // 80 -> 60
	case avg <= 300:
		score = 60 - (avg-150)*0.13 // 60 -> 40
	default:
		score = 30
	}
	score -= float64(failures) / float64(total) * 70
	return round1(Clamp(score, 0, 100))
}

// runDNS benchmarks the OS resolver and popular public resolvers, then grades
// the resolver applications will actually use.
func runDNS(ctx context.Context, opts Options, emit func(Event)) Result {
	started := time.Now()
	res := Result{ID: CheckDNS, Title: "DNS resolution", Category: "Names"}

	domains := opts.Domains
	if len(domains) > 8 {
		domains = domains[:8]
	}
	if len(domains) == 0 {
		domains = DefaultDomains
	}
	servers := opts.Resolvers
	if len(servers) == 0 {
		servers = DefaultResolvers
	}

	total := len(servers) * len(domains)
	done := 0
	var results []dnsServerResult

	for _, server := range servers {
		r := dnsServerResult{Server: server, Label: resolverLabel(server)}
		resolver := resolverFor(server, opts.Timeout)
		for _, domain := range domains {
			queryCtx, cancel := context.WithTimeout(ctx, opts.Timeout)
			qStart := time.Now()
			_, err := resolver.LookupHost(queryCtx, domain)
			elapsed := float64(time.Since(qStart).Microseconds()) / 1000
			cancel()

			r.Queries++
			if err != nil {
				r.Errors++
				elapsed = 0
			} else {
				r.Samples = append(r.Samples, round1(elapsed))
			}
			done++
			emit(Event{
				Type:     EventProgress,
				ID:       CheckDNS,
				Progress: float64(done) / float64(total),
				Note:     fmt.Sprintf("%s · %s", r.Label, domain),
			})
		}
		r.Stats = Summarize(r.Samples, r.Queries)
		r.Score = dnsScore(r.Stats.Avg, r.Errors, r.Queries)
		results = append(results, r)
	}

	sort.SliceStable(results, func(i, j int) bool {
		if results[i].Errors != results[j].Errors {
			return results[i].Errors < results[j].Errors
		}
		return results[i].Stats.Avg < results[j].Stats.Avg
	})

	var system, best *dnsServerResult
	for i := range results {
		switch results[i].Server {
		case "system":
			system = &results[i]
		default:
			if best == nil {
				best = &results[i]
			}
		}
	}
	if system == nil {
		system = &results[0]
	}
	if best == nil {
		best = &results[0]
	}

	for _, r := range results {
		label := r.Label
		if r.Server != "system" {
			label = fmt.Sprintf("%s (%s)", r.Label, r.Server)
		}
		res.Metrics = append(res.Metrics, Metric{
			Label: label,
			Value: fmt.Sprintf("%s avg · %d/%d ok", FormatMS(r.Stats.Avg), r.Queries-r.Errors, r.Queries),
			Hint:  fmt.Sprintf("max %s · score %.0f", FormatMS(r.Stats.Max), r.Score),
		})
	}
	res.Samples = system.Samples
	res.Score = system.Score

	switch {
	case system.Errors >= system.Queries:
		res.Status = StatusFail
		res.Message = "The system resolver could not resolve any test domain."
		res.Issues = append(res.Issues, Issue{
			Check: CheckDNS, Severity: StatusFail,
			Message: "DNS is not resolving names through the system resolver.",
			Hint:    fmt.Sprintf("Switch to a public resolver such as %s (%s).", best.Server, best.Label),
		})
	case system.Errors > 0:
		res.Status = StatusWarn
		res.Message = fmt.Sprintf("System resolver failed %d of %d lookups.", system.Errors, system.Queries)
		res.Issues = append(res.Issues, Issue{
			Check: CheckDNS, Severity: StatusWarn,
			Message: "Some DNS lookups failed, which shows up as random site failures.",
			Hint:    "If this repeats, set a public DNS resolver on the adapter.",
		})
	case system.Stats.Avg > 150:
		res.Status = StatusWarn
		res.Message = fmt.Sprintf("Slow DNS: %s average on the system resolver.", FormatMS(system.Stats.Avg))
		res.Issues = append(res.Issues, Issue{
			Check: CheckDNS, Severity: StatusWarn,
			Message: fmt.Sprintf("DNS lookups take %s on average.", FormatMS(system.Stats.Avg)),
			Hint:    fmt.Sprintf("%s answered in %s — consider using %s.", best.Label, FormatMS(best.Stats.Avg), best.Server),
		})
	default:
		res.Status = StatusPass
		res.Message = fmt.Sprintf("System resolver %s average · %s.", FormatMS(system.Stats.Avg), best.Label+" fastest")
	}

	if system != best && best.Errors == 0 && system.Errors == 0 && best.Stats.Avg > 0 && system.Stats.Avg > best.Stats.Avg*1.8 {
		res.Issues = append(res.Issues, Issue{
			Check: CheckDNS, Severity: StatusWarn,
			Message: fmt.Sprintf("System DNS is %.1fx slower than %s.", system.Stats.Avg/best.Stats.Avg, best.Label),
			Hint:    fmt.Sprintf("Consider setting %s as your primary DNS server.", best.Server),
		})
		if res.Status == StatusPass {
			res.Status = StatusWarn
		}
	}

	res.Duration = time.Since(started)
	return res
}
