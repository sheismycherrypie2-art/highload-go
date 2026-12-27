package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/http/pprof"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promauto"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"github.com/redis/go-redis/v9"
)

var (
	requests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "service_http_requests_total", Help: "Completed API requests",
	}, []string{"route", "status"})
	latency = promauto.NewHistogramVec(prometheus.HistogramOpts{
		Name: "service_http_duration_seconds", Help: "API server duration",
		Buckets: []float64{.001, .0025, .005, .01, .02, .05, .1, .25, .5, 1, 2},
	}, []string{"route"})
	processed = promauto.NewCounter(prometheus.CounterOpts{
		Name: "service_events_total", Help: "Successfully analyzed events",
	})
	readyEvents = promauto.NewCounter(prometheus.CounterOpts{
		Name: "service_ready_events_total", Help: "Events with full baseline",
	})
	anomalies = promauto.NewCounter(prometheus.CounterOpts{
		Name: "service_anomalies_total", Help: "Detected z-score anomalies",
	})
	cacheRequests = promauto.NewCounterVec(prometheus.CounterOpts{
		Name: "service_cache_requests_total", Help: "Cache lookup outcome",
	}, []string{"outcome"})
	queueDepth = promauto.NewGauge(prometheus.GaugeOpts{
		Name: "service_queue_depth", Help: "Observed buffered job count",
	})
)

type job struct {
	ctx    context.Context
	metric Metric
	done   chan jobResult
}

type jobResult struct {
	result Result
	err    error
}

type app struct {
	store *repository
	jobs  chan job
	wg    sync.WaitGroup
}

func newApp(store *repository, workers, capacity int) *app {
	a := &app{store: store, jobs: make(chan job, capacity)}
	for i := 0; i < workers; i++ {
		a.wg.Add(1)
		go a.worker()
	}
	return a
}

func (a *app) worker() {
	defer a.wg.Done()
	for j := range a.jobs {
		queueDepth.Set(float64(len(a.jobs)))
		if err := j.ctx.Err(); err != nil {
			j.done <- jobResult{err: err}
			continue
		}
		seq, history, err := a.store.append(j.ctx, j.metric)
		if err != nil {
			j.done <- jobResult{err: err}
			continue
		}
		r := analyze(seq, history)
		processed.Inc()
		if r.Ready {
			readyEvents.Inc()
		}
		if r.Anomaly {
			anomalies.Inc()
			slog.Info("anomaly", "sequence", seq, "rps", r.Metric.RPS, "z", r.ZScore)
		}
		if err := a.store.cache(j.ctx, seq, r); err != nil {
			cacheRequests.WithLabelValues("write_error").Inc()
		}
		j.done <- jobResult{result: r} // buffered: caller may have disconnected
	}
}

func apiJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiError(w http.ResponseWriter, status int, msg string) {
	apiJSON(w, status, map[string]string{"error": msg})
}

func (a *app) ingest(w http.ResponseWriter, r *http.Request) {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	var m Metric
	if err := dec.Decode(&m); err != nil || m.Timestamp.IsZero() ||
		math.IsNaN(m.CPU) || math.IsNaN(m.RPS) ||
		m.CPU < 0 || m.CPU > 100 || m.RPS < 0 || m.RPS > 1e9 {
		apiError(w, 400, "expected timestamp (RFC3339), cpu 0..100, rps 0..1e9")
		return
	}
	if err := dec.Decode(new(any)); err != io.EOF {
		apiError(w, 400, "expected exactly one JSON object")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	j := job{ctx: ctx, metric: m, done: make(chan jobResult, 1)}
	select {
	case a.jobs <- j:
		queueDepth.Set(float64(len(a.jobs)))
	case <-ctx.Done():
		apiError(w, 503, "request cancelled")
		return
	default:
		w.Header().Set("Retry-After", "1")
		apiError(w, 503, "analytics queue full")
		return
	}
	select {
	case out := <-j.done:
		if out.err != nil {
			apiError(w, 503, "storage or analytics unavailable")
			return
		}
		apiJSON(w, 200, out.result)
	case <-ctx.Done():
		apiError(w, 503, "analytics timeout")
	}
}

func (a *app) query(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
	defer cancel()
	bypass := r.URL.Query().Get("cache") == "off"
	if !bypass {
		b, err := a.store.cached(ctx)
		if err == nil {
			cacheRequests.WithLabelValues("hit").Inc()
			w.Header().Set("Content-Type", "application/json")
			w.Header().Set("X-Cache", "HIT")
			_, _ = w.Write(b)
			return
		}
		if !errors.Is(err, redis.Nil) {
			cacheRequests.WithLabelValues("read_error").Inc()
		} else {
			cacheRequests.WithLabelValues("miss").Inc()
		}
	} else {
		cacheRequests.WithLabelValues("bypass").Inc()
	}
	seq, history, err := a.store.history(ctx)
	if errors.Is(err, redis.Nil) {
		apiError(w, 404, "no metrics yet")
		return
	}
	if err != nil {
		apiError(w, 503, "history unavailable")
		return
	}
	result := analyze(seq, history)
	if !bypass {
		if err := a.store.cache(ctx, seq, result); err != nil {
			cacheRequests.WithLabelValues("write_error").Inc()
		}
	}
	w.Header().Set("X-Cache", map[bool]string{true: "BYPASS", false: "MISS"}[bypass])
	apiJSON(w, 200, result)
}

type recorder struct {
	http.ResponseWriter
	status int
}

func (w *recorder) WriteHeader(status int) {
	w.status = status
	w.ResponseWriter.WriteHeader(status)
}
func track(route string, handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &recorder{ResponseWriter: w, status: 200}
		handler(rec, r)
		requests.WithLabelValues(route, strconv.Itoa(rec.status)).Inc()
		latency.WithLabelValues(route).Observe(time.Since(start).Seconds())
	}
}

func (a *app) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /metrics", track("ingest", a.ingest))
	mux.Handle("GET /metrics", promhttp.Handler())
	mux.HandleFunc("GET /analyze", track("analyze", a.query))
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		apiJSON(w, 200, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		ctx, cancel := context.WithTimeout(r.Context(), time.Second)
		defer cancel()
		if a.store.rdb.Ping(ctx).Err() != nil {
			apiError(w, 503, "redis unavailable")
			return
		}
		apiJSON(w, 200, map[string]string{"status": "ready"})
	})
	return mux
}
func getenv(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}
func positive(key string, fallback int) int {
	v, err := strconv.Atoi(os.Getenv(key))
	if err != nil || v < 1 || v > 65536 {
		return fallback
	}
	return v
}
func main() {
	slog.SetDefault(slog.New(slog.NewJSONHandler(os.Stdout, nil)))
	repo := newRepository(getenv("REDIS_ADDR", "127.0.0.1:6379"),
		os.Getenv("REDIS_PASSWORD"), getenv("REDIS_PREFIX", "iot:v1"))
	defer repo.rdb.Close()
	a := newApp(repo, positive("WORKERS", 8), positive("QUEUE_SIZE", 1024))
	server := &http.Server{
		Addr: getenv("HTTP_ADDR", ":8080"), Handler: a.routes(),
		ReadHeaderTimeout: 2 * time.Second, ReadTimeout: 4 * time.Second,
		WriteTimeout: 4 * time.Second, IdleTimeout: 60 * time.Second,
		MaxHeaderBytes: 8192,
	}
	if os.Getenv("ENABLE_PPROF") == "true" {
		p := http.NewServeMux()
		p.HandleFunc("/debug/pprof/", pprof.Index)
		p.HandleFunc("/debug/pprof/profile", pprof.Profile)
		p.HandleFunc("/debug/pprof/heap", pprof.Handler("heap").ServeHTTP)
		go func() {
			profileServer := &http.Server{Addr: "127.0.0.1:6060", Handler: p, ReadHeaderTimeout: 2 * time.Second}
			slog.Info("pprof", "addr", profileServer.Addr)
			_ = profileServer.ListenAndServe()
		}()
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		slog.Info("http listening", "addr", server.Addr)
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("http failed", "error", err)
			stop()
		}
	}()
	<-ctx.Done()
	timeout, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := server.Shutdown(timeout); err != nil {
		// Avoid closing the jobs channel while a handler could still send.
		slog.Error("shutdown timeout", "error", err)
		return
	}
	close(a.jobs)
	a.wg.Wait()
	slog.Info("stopped")
}
