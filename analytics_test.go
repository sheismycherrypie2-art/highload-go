package main

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"
)

func sample(v float64) Metric { return Metric{Timestamp: time.Unix(1, 0).UTC(), CPU: 50, RPS: v} }
func TestWarmupAndStrictThreshold(t *testing.T) {
	h := []Metric{sample(120)}
	for i := 0; i < 50; i++ {
		h = append(h, sample(90+20*float64(i%2)))
	}
	r := analyze(51, h)
	if !r.Ready || r.Anomaly || math.Abs(r.ZScore-2) > 1e-10 {
		t.Fatalf("%+v", r)
	}
	h[0] = sample(121)
	if !analyze(51, h).Anomaly {
		t.Fatal("expected > 2 sigma")
	}
	if analyze(50, h[:50]).Ready {
		t.Fatal("warm-up must not detect")
	}
}
func TestConstantWindow(t *testing.T) {
	h := make([]Metric, 51)
	for i := range h {
		h[i] = sample(50)
	}
	if analyze(51, h).Anomaly {
		t.Fatal("stable window")
	}
	h[0] = sample(51)
	if !analyze(51, h).Anomaly {
		t.Fatal("zero sigma changed")
	}
}
func TestSyntheticQuality(t *testing.T) {
	// Independent seeded normal noise; periodic upward spikes are labeled in advance.
	rng := rand.New(rand.NewSource(42))
	h := make([]Metric, 0, 51)
	var tp, tn, fp, fn, good, normal, scored int
	for i := 0; i < 10050; i++ {
		truth := i%113 == 100
		v := 1000 + rng.NormFloat64()*20
		if truth {
			v += 250
		}
		h = append([]Metric{sample(v)}, h...)
		if len(h) > 51 {
			h = h[:51]
		}
		r := analyze(int64(i+1), h)
		if !r.Ready {
			continue
		}
		scored++
		switch {
		case truth && r.Anomaly:
			tp++
		case truth:
			fn++
		case r.Anomaly:
			fp++
		default:
			tn++
		}
		if !truth {
			normal++
			if math.Abs(r.Forecast-v)/v <= .1 {
				good++
			}
		}
	}
	acc := float64(tp+tn) / float64(scored)
	fpr := float64(fp) / float64(fp+tn)
	recall := float64(tp) / float64(tp+fn)
	pred := float64(good) / float64(normal)
	fmt.Printf("seed=42 evaluated=%d TP=%d TN=%d FP=%d FN=%d\n", scored, tp, tn, fp, fn)
	fmt.Printf("accuracy=%.4f FPR=%.4f recall=%.4f forecast_within_10pct_normal=%.4f (%d/%d)\n", acc, fpr, recall, pred, good, normal)
	if acc <= .7 || fpr >= .1 || pred <= .7 || recall <= .7 {
		t.Fatal("quality gates failed")
	}
}
