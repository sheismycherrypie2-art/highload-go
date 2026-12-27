package main

import (
	"math"
	"time"
)

const windowSize = 50
const threshold = 2.0

type Metric struct {
	Timestamp time.Time `json:"timestamp"`
	CPU       float64   `json:"cpu"`
	RPS       float64   `json:"rps"`
}

type Result struct {
	Sequence int64   `json:"sequence"`
	Metric   Metric  `json:"metric"`
	Count    int     `json:"baseline_count"`
	Forecast float64 `json:"forecast_rps"`
	Rolling  float64 `json:"rolling_average_rps"`
	Sigma    float64 `json:"sigma"`
	ZScore   float64 `json:"z_score"`
	Ready    bool    `json:"ready"`
	Anomaly  bool    `json:"anomaly"`
}

// history is newest first; history[0] is the current observation.
// Predict using preceding observations only; never leak the target.
func analyze(seq int64, history []Metric) Result {
	r := Result{Sequence: seq, Metric: history[0]}
	if len(history) > windowSize+1 {
		history = history[:windowSize+1]
	}
	r.Count = len(history) - 1
	n := float64(r.Count)
	// Welford's algorithm avoids subtracting two large squared sums.
	var mean, m2 float64
	for i, m := range history[1:] {
		delta := m.RPS - mean
		mean += delta / float64(i+1)
		m2 += delta * (m.RPS - mean)
	}
	r.Forecast = mean
	if n > 0 {
		r.Sigma = math.Sqrt(math.Max(0, m2/n))
	}
	r.Ready = r.Count == windowSize
	if r.Ready {
		diff := r.Metric.RPS - mean
		if r.Sigma == 0 {
			// A constant baseline: any change exceeds 2*sigma.
			// Keep JSON finite; null is avoided by a signed finite sentinel.
			if diff != 0 {
				r.ZScore = math.Copysign(math.MaxFloat64, diff)
				r.Anomaly = true
			}
		} else {
			r.ZScore = diff / r.Sigma
			r.Anomaly = math.Abs(r.ZScore) > threshold
		}
	}
	// The smoothed series includes the current sample, at most 50 events.
	var total float64
	k := min(len(history), windowSize)
	for _, m := range history[:k] {
		total += m.RPS
	}
	r.Rolling = total / float64(k)
	return r
}
