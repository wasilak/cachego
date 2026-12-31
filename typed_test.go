package cachego_test

import (
	"context"
	"errors"
	"runtime"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
	"go.opentelemetry.io/otel"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

type user struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func newMemory(t *testing.T) cachego.CacheInterface {
	t.Helper()

	c, err := cachego.New(t.Context(), config.Config{Type: "memory", Expiration: "1m"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	return c
}

func TestTypedRoundTrip(t *testing.T) {
	users := cachego.NewTyped[user](newMemory(t))

	if _, found, err := users.Get("u1"); err != nil || found {
		t.Fatalf("Get on empty cache = found %v, err %v", found, err)
	}

	if err := users.Set("u1", user{ID: 1, Name: "Ada"}); err != nil {
		t.Fatal(err)
	}

	got, found, err := users.Get("u1")
	if err != nil || !found || got != (user{ID: 1, Name: "Ada"}) {
		t.Errorf("Get = %+v, %v, %v", got, found, err)
	}
}

func TestGetOrLoadLoadsOnceForConcurrentCallers(t *testing.T) {
	users := cachego.NewTyped[user](newMemory(t))

	var calls atomic.Int32
	release := make(chan struct{})
	load := func(context.Context) (user, error) {
		calls.Add(1)
		<-release
		return user{ID: 7, Name: "Grace"}, nil
	}

	const callers = 20
	var wg sync.WaitGroup
	results := make([]user, callers)
	for i := range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			v, err := users.GetOrLoad(t.Context(), "u7", load)
			if err != nil {
				t.Error(err)
			}
			results[i] = v
		}()
	}

	// All callers are either inside the loader or waiting for it once the first one is in.
	for calls.Load() == 0 {
		runtime.Gosched()
	}
	close(release)
	wg.Wait()

	if n := calls.Load(); n != 1 {
		t.Errorf("loader ran %d times, want 1", n)
	}
	for i, v := range results {
		if v.ID != 7 {
			t.Errorf("caller %d got %+v", i, v)
		}
	}

	// The next call is served from the cache.
	if _, err := users.GetOrLoad(t.Context(), "u7", load); err != nil {
		t.Fatal(err)
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("loader ran again after the value was cached (%d calls)", n)
	}
}

func TestGetOrLoadDoesNotCacheLoaderErrors(t *testing.T) {
	users := cachego.NewTyped[user](newMemory(t))
	boom := errors.New("boom")

	if _, err := users.GetOrLoad(t.Context(), "u", func(context.Context) (user, error) { return user{}, boom }); !errors.Is(err, boom) {
		t.Fatalf("err = %v, want boom", err)
	}

	got, err := users.GetOrLoad(t.Context(), "u", func(context.Context) (user, error) { return user{ID: 2}, nil })
	if err != nil || got.ID != 2 {
		t.Errorf("second call = %+v, %v; the error must not be cached", got, err)
	}
}

// A value that does not decode (written by other code, or by an older shape of T) is a miss.
func TestGetOrLoadTreatsUndecodableValueAsMiss(t *testing.T) {
	c := newMemory(t)
	if err := c.Set("u", []byte("not json")); err != nil {
		t.Fatal(err)
	}

	users := cachego.NewTyped[user](c)
	got, err := users.GetOrLoad(t.Context(), "u", func(context.Context) (user, error) { return user{ID: 3}, nil })
	if err != nil || got.ID != 3 {
		t.Errorf("GetOrLoad = %+v, %v", got, err)
	}

	if _, _, err := users.Get("u"); err != nil {
		t.Errorf("the reloaded value should replace the bad one: %v", err)
	}
}

func TestGetOrLoadCountsHitsAndMisses(t *testing.T) {
	reader := sdkmetric.NewManualReader()
	previous := otel.GetMeterProvider()
	otel.SetMeterProvider(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { otel.SetMeterProvider(previous) })

	users := cachego.NewTyped[user](newMemory(t))
	load := func(context.Context) (user, error) { return user{ID: 1}, nil }

	for range 3 { // 1 miss, then 2 hits
		if _, err := users.GetOrLoad(t.Context(), "u", load); err != nil {
			t.Fatal(err)
		}
	}

	var rm metricdata.ResourceMetrics
	if err := reader.Collect(t.Context(), &rm); err != nil {
		t.Fatal(err)
	}

	got := map[string]int64{}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name != "cachego.requests" {
				continue
			}
			sum := m.Data.(metricdata.Sum[int64])
			for _, dp := range sum.DataPoints {
				result, _ := dp.Attributes.Value("result")
				got[result.AsString()] += dp.Value
			}
		}
	}

	if got["hit"] != 2 || got["miss"] != 1 {
		t.Errorf("cachego.requests = %v, want hit=2 miss=1", got)
	}
}
