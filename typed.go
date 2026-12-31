package cachego

import (
	"context"
	"encoding/json"
	"log/slog"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
	"golang.org/x/sync/singleflight"
)

// Typed is a typed view of a CacheInterface. It stores values of type T as JSON, so you work
// with your own types instead of []byte. It adds GetOrLoad, which collapses concurrent loads of
// the same key into one call, and counts cache hits and misses in the OpenTelemetry metric
// "cachego.requests" (attribute "result": "hit" or "miss"). The metric is a no-op until you
// install a meter provider.
//
// A Typed does not own the cache: closing it stays with the caller. It is safe for concurrent use.
type Typed[T any] struct {
	cache    CacheInterface
	group    singleflight.Group
	requests metric.Int64Counter
}

// NewTyped wraps cache. Use one Typed per value type; several may share one cache as long as
// their keys do not overlap.
func NewTyped[T any](cache CacheInterface) *Typed[T] {
	// The error is only possible for an invalid instrument name; this one is valid.
	requests, _ := otel.Meter("github.com/wasilak/cachego").Int64Counter(
		"cachego.requests",
		metric.WithDescription("GetOrLoad lookups, by result (hit or miss)"),
	)

	return &Typed[T]{cache: cache, requests: requests}
}

// Get returns the value for key. found is false when the key is missing or expired. A stored
// value that does not decode into T is an error.
func (t *Typed[T]) Get(key string) (value T, found bool, err error) {
	raw, found, err := t.cache.Get(key)
	if err != nil || !found {
		return value, false, err
	}

	if err := json.Unmarshal(raw, &value); err != nil {
		var zero T
		return zero, false, err
	}

	return value, true, nil
}

// Set stores value under key with the cache's expiration.
func (t *Typed[T]) Set(key string, value T) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}

	return t.cache.Set(key, raw)
}

// GetOrLoad returns the cached value for key. On a miss it calls load, stores the result and
// returns it. When several goroutines miss on the same key at once, load runs once and they all
// get its result. The context of the first caller is passed to load.
//
// An error from load is returned and not cached. A value in the cache that does not decode into
// T counts as a miss and is replaced. If storing the loaded value fails, the value is still
// returned and the failure is logged: the caller got what it asked for, and only the next call
// pays for it.
func (t *Typed[T]) GetOrLoad(ctx context.Context, key string, load func(context.Context) (T, error)) (T, error) {
	if value, found, err := t.Get(key); err == nil && found {
		t.count(ctx, "hit")
		return value, nil
	}

	t.count(ctx, "miss")

	result, err, _ := t.group.Do(key, func() (any, error) {
		// A caller that waited for the previous flight finds its value here.
		if value, found, err := t.Get(key); err == nil && found {
			return value, nil
		}

		value, err := load(ctx)
		if err != nil {
			return nil, err
		}

		if err := t.Set(key, value); err != nil {
			slog.WarnContext(ctx, "cachego: failed to store the loaded value", slog.String("key", key), slog.Any("error", err))
		}

		return value, nil
	})
	if err != nil {
		var zero T
		return zero, err
	}

	return result.(T), nil
}

func (t *Typed[T]) count(ctx context.Context, result string) {
	t.requests.Add(ctx, 1, metric.WithAttributes(attribute.String("result", result)))
}
