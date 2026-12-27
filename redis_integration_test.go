package main

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestRedisSharedWindow(t *testing.T) {
	addr := os.Getenv("REDIS_INTEGRATION_ADDR")
	if addr == "" {
		t.Skip("set REDIS_INTEGRATION_ADDR for real Redis")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	prefix := "test:" + strconv.FormatInt(time.Now().UnixNano(), 10)
	a := newRepository(addr, os.Getenv("REDIS_PASSWORD"), prefix)
	b := newRepository(addr, os.Getenv("REDIS_PASSWORD"), prefix)
	defer a.rdb.Close()
	defer b.rdb.Close()
	defer a.rdb.Del(context.Background(), a.keys...)
	const n = 100
	seqs := make(chan int64, n)
	var wg sync.WaitGroup
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			s := a
			if i%2 == 0 {
				s = b
			}
			seq, h, err := s.append(ctx, sample(float64(i+1)))
			if err != nil {
				t.Errorf("append: %v", err)
				return
			}
			if err := s.cache(ctx, seq, analyze(seq, h)); err != nil {
				t.Errorf("cache: %v", err)
			}
			seqs <- seq
		}(i)
	}
	wg.Wait()
	close(seqs)
	seen := map[int64]bool{}
	for seq := range seqs {
		if seen[seq] {
			t.Fatalf("duplicate sequence %d", seq)
		}
		seen[seq] = true
	}
	seq, h, err := a.history(ctx)
	if err != nil || seq != n || len(h) != 51 || len(seen) != n {
		t.Fatalf("seq=%d len=%d distinct=%d err=%v", seq, len(h), len(seen), err)
	}
	if err := b.cache(ctx, seq, analyze(seq, h)); err != nil {
		t.Fatal(err)
	}
	if err := a.cache(ctx, 1, Result{Sequence: 1}); err != nil {
		t.Fatal(err)
	}
	cached, err := b.cached(ctx)
	var result Result
	if err != nil || json.Unmarshal(cached, &result) != nil || result.Sequence != n {
		t.Fatalf("stale cache: %s (%v)", cached, err)
	}
	t.Logf("%d unique updates from two independent Redis clients; sequence=%d, history=%d, cache=%d", len(seen), seq, len(h), result.Sequence)
}
