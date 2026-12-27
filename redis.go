package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/redis/go-redis/v9"
)

type repository struct {
	rdb  *redis.Client
	keys []string
}

// Storage, not statistics: atomic append + snapshot, shared across every pod.
// Invalidation and write ordering prevent an old result from replacing a newer one.
var appendScript = redis.NewScript(`
local seq = redis.call('INCR', KEYS[2])
redis.call('LPUSH', KEYS[1], tostring(seq)..'|'..ARGV[1])
redis.call('LTRIM', KEYS[1], 0, 50)
redis.call('DEL', KEYS[3])
return redis.call('LRANGE', KEYS[1], 0, 50)
`)
var publishScript = redis.NewScript(`
if redis.call('GET', KEYS[2]) == ARGV[1] then
  redis.call('SET', KEYS[3], ARGV[2], 'EX', 120)
  return 1
end
return 0
`)

func newRepository(addr, password, prefix string) *repository {
	return &repository{
		rdb: redis.NewClient(&redis.Options{
			Addr: addr, Password: password, PoolSize: 64,
			DialTimeout: time.Second, ReadTimeout: time.Second,
			WriteTimeout: time.Second, MaxRetries: -1,
		}),
		keys: []string{prefix + ":history", prefix + ":sequence", prefix + ":cache"},
	}
}

func decodeHistory(rows []string) (int64, []Metric, error) {
	if len(rows) == 0 {
		return 0, nil, redis.Nil
	}
	var seq int64
	metrics := make([]Metric, 0, len(rows))
	for i, row := range rows {
		number, payload, ok := strings.Cut(row, "|")
		if !ok {
			return 0, nil, errors.New("invalid history entry")
		}
		if i == 0 {
			var err error
			seq, err = strconv.ParseInt(number, 10, 64)
			if err != nil {
				return 0, nil, err
			}
		}
		var m Metric
		if err := json.Unmarshal([]byte(payload), &m); err != nil {
			return 0, nil, err
		}
		metrics = append(metrics, m)
	}
	return seq, metrics, nil
}

func (s *repository) append(ctx context.Context, metric Metric) (int64, []Metric, error) {
	payload, err := json.Marshal(metric)
	if err != nil {
		return 0, nil, err
	}
	raw, err := appendScript.Run(ctx, s.rdb, s.keys, string(payload)).Result()
	if err != nil {
		return 0, nil, err
	}
	items, ok := raw.([]interface{})
	if !ok {
		return 0, nil, fmt.Errorf("unexpected redis result: %T", raw)
	}
	rows := make([]string, len(items))
	for i, v := range items {
		var ok bool
		rows[i], ok = v.(string)
		if !ok {
			return 0, nil, fmt.Errorf("unexpected row: %T", v)
		}
	}
	return decodeHistory(rows)
}

func (s *repository) history(ctx context.Context) (int64, []Metric, error) {
	rows, err := s.rdb.LRange(ctx, s.keys[0], 0, windowSize).Result()
	if err != nil {
		return 0, nil, err
	}
	return decodeHistory(rows)
}

func (s *repository) cache(ctx context.Context, seq int64, r Result) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	return publishScript.Run(ctx, s.rdb, s.keys, strconv.FormatInt(seq, 10), string(b)).Err()
}

func (s *repository) cached(ctx context.Context) ([]byte, error) {
	return s.rdb.Get(ctx, s.keys[2]).Bytes()
}
