package redis

import (
	"context"
	"fmt"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/itujun/paysim-backend/internal/domain"
)

// RateLimiter: GCRA (domain.RateLimit) dalam satu skrip Lua per request. State per key hanya TAT
// (mikrodetik, string `ratelimit:{policy}:{subjek}`) dengan PEXPIRE = sampai jatah penuh kembali.
// Waktu diambil dari redis.call('TIME'), bukan jam aplikasi: satu sumber waktu walau kelak ada
// beberapa instance API dengan jam yang bergeser.
type RateLimiter struct {
	rdb goredis.Scripter
}

var _ domain.RateLimiter = RateLimiter{}

func NewRateLimiter(c *Client) RateLimiter { return RateLimiter{rdb: c.Client} }

// gcraScript: ARGV[1] = interval (µs), ARGV[2] = period (µs), ARGV[3] = 1 (allow) | -1 (refund).
// Rumus identik domain.RateLimit.Allow/Refund. Angka ditulis eksplisit '%.0f' (waktu µs = 16
// digit): tostring Lua 5.1 membulatkan ke 14 digit. Redis 8 sendiri mengonversi argumen angka
// redis.call dengan presisi penuh (terverifikasi), jadi ini pengaman bila kelak lewat string.
// Hasil: {allowed, remaining, retry_after_us, reset_after_us}.
var gcraScript = goredis.NewScript(`
local t = redis.call('TIME')
local now = tonumber(t[1]) * 1000000 + tonumber(t[2])
local interval = tonumber(ARGV[1])
local period = tonumber(ARGV[2])
local tat = tonumber(redis.call('GET', KEYS[1]) or 0)
if tat < now then tat = now end

if ARGV[3] == '-1' then
  tat = tat - interval
  if tat <= now then
    redis.call('DEL', KEYS[1])
  else
    redis.call('SET', KEYS[1], string.format('%.0f', tat), 'PX', math.ceil((tat - now) / 1000))
  end
  return {1, 0, 0, 0}
end

local nxt = tat + interval
local allow_at = nxt - period
if allow_at > now then
  return {0, 0, allow_at - now, tat - now}
end
redis.call('SET', KEYS[1], string.format('%.0f', nxt), 'PX', math.ceil((nxt - now) / 1000))
return {1, math.floor((period - (nxt - now)) / interval), 0, nxt - now}
`)

func (r RateLimiter) run(ctx context.Context, key string, l domain.RateLimit, op string) ([]int64, error) {
	if !l.Valid() {
		return nil, fmt.Errorf("redis: rate limit %q: limit tidak valid %+v", key, l)
	}
	vals, err := gcraScript.Run(ctx, r.rdb, []string{key},
		l.Interval().Microseconds(), l.Period.Microseconds(), op).Int64Slice()
	if err != nil {
		return nil, fmt.Errorf("redis: rate limit: %w", err)
	}
	if len(vals) != 4 {
		return nil, fmt.Errorf("redis: rate limit: hasil skrip %v", vals)
	}
	return vals, nil
}

func (r RateLimiter) Allow(ctx context.Context, key string, l domain.RateLimit) (domain.RateLimitDecision, error) {
	v, err := r.run(ctx, key, l, "1")
	if err != nil {
		return domain.RateLimitDecision{}, err
	}
	return domain.RateLimitDecision{
		Allowed:    v[0] == 1,
		Remaining:  int(v[1]),
		RetryAfter: time.Duration(v[2]) * time.Microsecond,
		ResetAfter: time.Duration(v[3]) * time.Microsecond,
	}, nil
}

func (r RateLimiter) Refund(ctx context.Context, key string, l domain.RateLimit) error {
	_, err := r.run(ctx, key, l, "-1")
	return err
}
