package check

import (
	"math"
	"sort"
)

// Stats summarises a series of round-trip samples.
type Stats struct {
	Sent   int     `json:"sent"`
	Recv   int     `json:"received"`
	Loss   float64 `json:"loss_pct"`
	Min    float64 `json:"min_ms"`
	Avg    float64 `json:"avg_ms"`
	Max    float64 `json:"max_ms"`
	Jitter float64 `json:"jitter_ms"`
	P95    float64 `json:"p95_ms"`
}

// Summarize computes descriptive statistics. sent may be larger than
// len(samples) when probes were lost or timed out.
func Summarize(samples []float64, sent int) Stats {
	if sent < len(samples) {
		sent = len(samples)
	}
	st := Stats{Sent: sent, Recv: len(samples)}
	if sent > 0 {
		st.Loss = round1(float64(sent-len(samples)) / float64(sent) * 100)
	}
	if len(samples) == 0 {
		return st
	}
	sum := 0.0
	for _, v := range samples {
		sum += v
	}
	st.Avg = round1(sum / float64(len(samples)))
	st.Min = samples[0]
	st.Max = samples[0]
	for _, v := range samples {
		if v < st.Min {
			st.Min = v
		}
		if v > st.Max {
			st.Max = v
		}
	}
	st.Min = round1(st.Min)
	st.Max = round1(st.Max)
	if len(samples) > 1 {
		jitter := 0.0
		for i := 1; i < len(samples); i++ {
			jitter += math.Abs(samples[i] - samples[i-1])
		}
		st.Jitter = round1(jitter / float64(len(samples)-1))
	}
	sorted := append([]float64(nil), samples...)
	sort.Float64s(sorted)
	idx := int(math.Ceil(0.95*float64(len(sorted)))) - 1
	if idx < 0 {
		idx = 0
	}
	st.P95 = round1(sorted[idx])
	return st
}

func round1(v float64) float64 {
	return math.Round(v*10) / 10
}

// scoreLatency grades average RTT, loss and jitter on a 0-100 scale.
func scoreLatency(st Stats) float64 {
	var score float64
	switch {
	case st.Recv == 0:
		return 0
	case st.Avg <= 25:
		score = 100
	case st.Avg <= 45:
		score = 100 - (st.Avg-25)*0.75 // 100 -> 85
	case st.Avg <= 80:
		score = 85 - (st.Avg-45)*0.57 // 85 -> 65
	case st.Avg <= 150:
		score = 65 - (st.Avg-80)*0.43 // 65 -> 35
	case st.Avg <= 300:
		score = 35 - (st.Avg-150)*0.15 // 35 -> 12.5
	default:
		score = 10
	}
	score -= st.Loss * 4
	if st.Jitter > 15 {
		score -= math.Min(20, (st.Jitter-15)*0.5)
	}
	return round1(Clamp(score, 0, 100))
}

// scoreThroughput grades a transfer rate in Mbps.
func scoreThroughput(mbps float64) float64 {
	switch {
	case mbps <= 0:
		return 0
	case mbps >= 200:
		return 100
	case mbps >= 100:
		return 95
	case mbps >= 50:
		return 88
	case mbps >= 25:
		return 78
	case mbps >= 10:
		return 64
	case mbps >= 5:
		return 50
	case mbps >= 2:
		return 35
	default:
		return 20
	}
}

// scoreBufferbloat grades the latency increase measured under saturation.
func scoreBufferbloat(increaseMS float64) float64 {
	switch {
	case increaseMS <= 10:
		return 100
	case increaseMS <= 30:
		return 92 - (increaseMS-10)*0.6 // 92 -> 80
	case increaseMS <= 60:
		return 80 - (increaseMS-30)*0.7 // 80 -> 59
	case increaseMS <= 150:
		return 59 - (increaseMS-60)*0.4 // 59 -> 23
	case increaseMS <= 300:
		return 23 - (increaseMS-150)*0.1 // 23 -> 8
	default:
		return 5
	}
}
