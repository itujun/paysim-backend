package redis

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"strconv"
	"time"

	goredis "github.com/redis/go-redis/v9"

	"github.com/itujun/paysim-backend/internal/domain"
)

// IdempotencyStore menyimpan state Idempotency-Key sebagai hash Redis
// `idempotency:{user_id}:{endpoint}:{key}` dengan field status, token, hash, code, ctype, body.
// Setiap operasi satu skrip Lua (atomik di Redis): cek-lalu-ubah tidak bisa disela request lain.
type IdempotencyStore struct {
	rdb goredis.Scripter
}

var _ domain.IdempotencyStore = IdempotencyStore{}

func NewIdempotencyStore(c *Client) IdempotencyStore { return IdempotencyStore{rdb: c.Client} }

func idempotencyKey(s domain.IdempotencyScope) string {
	return "idempotency:" + s.UserID.String() + ":" + s.Endpoint + ":" + s.Key
}

// beginScript: key ada → kembalikan isinya (HGETALL) tanpa mengubah apa pun; tidak ada → buat
// status processing + token pemilik + PEXPIRE, kembalikan nil. Setara SET NX, plus membaca state
// lama dalam operasi yang sama (tanpa jendela "SET gagal, lalu key hilang sebelum GET").
var beginScript = goredis.NewScript(`
if redis.call('EXISTS', KEYS[1]) == 1 then
  return redis.call('HGETALL', KEYS[1])
end
redis.call('HSET', KEYS[1], 'status', 'processing', 'token', ARGV[1], 'hash', ARGV[2])
redis.call('PEXPIRE', KEYS[1], ARGV[3])
return false
`)

// completeScript: hanya pemegang token yang boleh menyimpan response (request yang melewati TTL
// tidak menimpa key milik request lain). 1 = tersimpan, 0 = bukan pemilik.
var completeScript = goredis.NewScript(`
if redis.call('HGET', KEYS[1], 'token') ~= ARGV[1] then
  return 0
end
redis.call('HSET', KEYS[1], 'status', 'completed', 'code', ARGV[2], 'ctype', ARGV[3], 'body', ARGV[4])
redis.call('PEXPIRE', KEYS[1], ARGV[5])
return 1
`)

var releaseScript = goredis.NewScript(`
if redis.call('HGET', KEYS[1], 'token') ~= ARGV[1] then
  return 0
end
redis.call('DEL', KEYS[1])
return 1
`)

func (s IdempotencyStore) Begin(ctx context.Context, sc domain.IdempotencyScope, requestHash string, ttl time.Duration) (string, *domain.IdempotencyRecord, error) {
	token := rand.Text()
	vals, err := beginScript.Run(ctx, s.rdb, []string{idempotencyKey(sc)}, token, requestHash, ttl.Milliseconds()).StringSlice()
	if errors.Is(err, goredis.Nil) {
		return token, nil, nil // key baru diambil request ini
	}
	if err != nil {
		return "", nil, fmt.Errorf("redis: idempotency begin: %w", err)
	}
	rec, err := toRecord(vals)
	if err != nil {
		return "", nil, err
	}
	return "", &rec, nil
}

func toRecord(vals []string) (domain.IdempotencyRecord, error) {
	f := make(map[string]string, len(vals)/2)
	for i := 0; i+1 < len(vals); i += 2 {
		f[vals[i]] = vals[i+1]
	}
	rec := domain.IdempotencyRecord{Status: domain.IdempotencyStatus(f["status"]), RequestHash: f["hash"]}
	switch rec.Status {
	case domain.IdempotencyProcessing:
	case domain.IdempotencyCompleted:
		code, err := strconv.Atoi(f["code"])
		if err != nil {
			return domain.IdempotencyRecord{}, fmt.Errorf("redis: idempotency record: code %q: %w", f["code"], err)
		}
		rec.Response = domain.StoredResponse{StatusCode: code, ContentType: f["ctype"], Body: []byte(f["body"])}
	default:
		return domain.IdempotencyRecord{}, fmt.Errorf("redis: idempotency record: status %q tidak dikenal", rec.Status)
	}
	return rec, nil
}

func (s IdempotencyStore) Complete(ctx context.Context, sc domain.IdempotencyScope, token string, res domain.StoredResponse, ttl time.Duration) error {
	n, err := completeScript.Run(ctx, s.rdb, []string{idempotencyKey(sc)},
		token, res.StatusCode, res.ContentType, res.Body, ttl.Milliseconds()).Int()
	if err != nil {
		return fmt.Errorf("redis: idempotency complete: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("redis: idempotency complete: %w", domain.ErrIdempotencyNotOwner)
	}
	return nil
}

func (s IdempotencyStore) Release(ctx context.Context, sc domain.IdempotencyScope, token string) error {
	n, err := releaseScript.Run(ctx, s.rdb, []string{idempotencyKey(sc)}, token).Int()
	if err != nil {
		return fmt.Errorf("redis: idempotency release: %w", err)
	}
	if n == 0 {
		return fmt.Errorf("redis: idempotency release: %w", domain.ErrIdempotencyNotOwner)
	}
	return nil
}
