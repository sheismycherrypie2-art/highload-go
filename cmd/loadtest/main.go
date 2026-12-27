package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"sort"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	seconds float64
	status  int
}
type report struct {
	Mode          string      `json:"mode"`
	Target        int         `json:"target_rps"`
	Scheduled     int64       `json:"scheduled"`
	Started       int64       `json:"started"`
	Success       int64       `json:"successful"`
	Failed        int64       `json:"failed"`
	Dropped       int64       `json:"dropped"`
	Duration      float64     `json:"duration_seconds"`
	SuccessfulRPS float64     `json:"successful_rps"`
	SuccessPct    float64     `json:"success_pct_of_scheduled"`
	MeanMS        float64     `json:"mean_ms"`
	P50MS         float64     `json:"p50_ms"`
	P95MS         float64     `json:"p95_ms"`
	P99MS         float64     `json:"p99_ms"`
	Statuses      map[int]int `json:"statuses"`
}

func pct(a []float64, p float64) float64 {
	if len(a) == 0 {
		return 0
	}
	i := int(math.Ceil(float64(len(a))*p)) - 1
	return a[max(0, i)]
}
func main() {
	url := flag.String("url", "http://127.0.0.1:8080", "target base URL")
	mode := flag.String("mode", "ingest", "ingest, cache, bypass")
	host := flag.String("host", "", "optional HTTP Host for Ingress")
	rate := flag.Int("rps", 1200, "scheduled requests per second")
	dur := flag.Duration("duration", 60*time.Second, "scheduling duration")
	workers := flag.Int("workers", 128, "concurrent workers")
	out := flag.String("out", "", "optional JSON file")
	flag.Parse()
	if *rate <= 0 || *rate > 20000 || *workers <= 0 || *dur <= 0 ||
		(*mode != "ingest" && *mode != "cache" && *mode != "bypass") {
		panic("invalid flags")
	}
	c := &http.Client{Timeout: 4 * time.Second, Transport: &http.Transport{
		MaxIdleConns: *workers, MaxIdleConnsPerHost: *workers, MaxConnsPerHost: *workers,
	}}
	defer c.CloseIdleConnections()
	jobs := make(chan int64, *workers*2)
	results := make(chan result, *workers*2)
	var wg sync.WaitGroup
	var dropped, scheduled, started atomic.Int64
	// Separate scheduling from requests: report queue drops instead of hiding them.
	for i := 0; i < *workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := range jobs {
				started.Add(1)
				start := time.Now()
				var req *http.Request
				if *mode == "ingest" {
					rps := 1000 + 20*math.Sin(float64(n)/7)
					if n%113 == 100 {
						rps += 250
					}
					b, _ := json.Marshal(map[string]any{"timestamp": time.Now().UTC(), "cpu": 50, "rps": rps})
					req, _ = http.NewRequest(http.MethodPost, *url+"/metrics", bytes.NewReader(b))
					req.Header.Set("Content-Type", "application/json")
				} else {
					path := "/analyze"
					if *mode == "bypass" {
						path += "?cache=off"
					}
					req, _ = http.NewRequest(http.MethodGet, *url+path, nil)
				}
				if *host != "" {
					req.Host = *host
				}
				status := 0
				res, err := c.Do(req)
				if err == nil {
					_, err = io.Copy(io.Discard, res.Body)
					res.Body.Close()
					if err == nil {
						status = res.StatusCode
					}
				}
				results <- result{time.Since(start).Seconds(), status}
			}
		}()
	}
	// Collect concurrently, and measure client-side request latency.
	rep := report{Mode: *mode, Target: *rate, Statuses: map[int]int{}}
	latencies := make([]float64, 0, int(float64(*rate)*dur.Seconds()))
	collectDone := make(chan struct{})
	go func() {
		for v := range results {
			rep.Statuses[v.status]++
			if v.status >= 200 && v.status < 300 {
				rep.Success++
				ms := v.seconds * 1000
				rep.MeanMS += ms
				latencies = append(latencies, ms)
			} else {
				rep.Failed++
			}
		}
		close(collectDone)
	}()
	start := time.Now()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	// Fractional rate accounting based on elapsed time limits timer drift.
	for t := range ticker.C {
		elapsed := min(t.Sub(start), *dur)
		expected := int64(elapsed.Seconds() * float64(*rate))
		for scheduled.Load() < expected {
			n := scheduled.Add(1)
			select {
			case jobs <- n:
			default:
				dropped.Add(1)
			}
		}
		if elapsed >= *dur {
			break
		}
	}
	close(jobs)
	wg.Wait()
	close(results)
	<-collectDone
	rep.Duration = time.Since(start).Seconds()
	rep.Scheduled = scheduled.Load()
	rep.Dropped = dropped.Load()
	rep.Started = started.Load()
	rep.SuccessfulRPS = float64(rep.Success) / rep.Duration
	if rep.Scheduled > 0 {
		rep.SuccessPct = 100 * float64(rep.Success) / float64(rep.Scheduled)
	}
	if rep.Success > 0 {
		rep.MeanMS /= float64(rep.Success)
	}
	sort.Float64s(latencies)
	rep.P50MS = pct(latencies, .5)
	rep.P95MS = pct(latencies, .95)
	rep.P99MS = pct(latencies, .99)
	b, _ := json.MarshalIndent(rep, "", "  ")
	fmt.Println(string(b))
	if *out != "" {
		if err := os.WriteFile(*out, append(b, '\n'), 0644); err != nil {
			panic(err)
		}
	}
	if rep.SuccessPct < 99 {
		os.Exit(1)
	}
}
