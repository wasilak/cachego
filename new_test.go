package cachego_test

import (
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
	"github.com/wasilak/cachego/providers"
)

// New keeps no state: it reads only the defaults and writes nothing to package variables.
func TestNewLeavesGlobalsAlone(t *testing.T) {
	resetGlobals(t)
	cachego.CacheInstance = nil
	before := config.DefaultConfig

	c, err := cachego.New(t.Context(), config.Config{Type: "memory", Expiration: "3m", Path: "/elsewhere"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	if !reflect.DeepEqual(config.DefaultConfig, before) {
		t.Errorf("New changed config.DefaultConfig: %+v", config.DefaultConfig)
	}
	if cachego.CacheInstance != nil {
		t.Errorf("New set CacheInstance to %T", cachego.CacheInstance)
	}
	if got := c.GetConfig().TTL; got != 3*time.Minute {
		t.Errorf("TTL = %v, want 3m", got)
	}
}

// Values that an earlier CacheInit left in DefaultConfig must not leak into New.
func TestNewIgnoresValuesLeftByCacheInit(t *testing.T) {
	resetGlobals(t)
	cachego.CacheInstance = nil

	if _, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory", Expiration: "1m", RedisDB: 7}); err != nil {
		t.Fatal(err)
	}

	c, err := cachego.New(t.Context(), config.Config{Type: "memory"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })

	if got := c.GetConfig().TTL; got != 10*time.Minute {
		t.Errorf("TTL = %v, want the built-in default 10m, not the 1m from CacheInit", got)
	}
	if got := c.GetConfig().RedisDB; got != 0 {
		t.Errorf("RedisDB = %d, want the built-in default 0", got)
	}
}

// New does not close other instances, and CacheInit does not close the ones from New.
func TestNewInstancesAreIndependent(t *testing.T) {
	resetGlobals(t)
	cachego.CacheInstance = nil

	a, err := cachego.New(t.Context(), config.Config{Type: "redis", RedisHost: miniredis.RunT(t).Addr()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	b, err := cachego.New(t.Context(), config.Config{Type: "valkey", RedisHost: miniredis.RunT(t).Addr()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })

	g, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = g.Close() })

	for name, c := range map[string]cachego.CacheInterface{"a": a, "b": b, "global": g} {
		t.Run(name, func(t *testing.T) { roundTrip(t, c) })
	}

	if err := a.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := a.Get("k"); err == nil {
		t.Error("a should be closed")
	}
	roundTrip(t, b)
	roundTrip(t, g)
}

func TestNewBadgerOnTwoPaths(t *testing.T) {
	a, err := cachego.New(t.Context(), config.Config{Type: "badger", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = a.Close() })

	b, err := cachego.New(t.Context(), config.Config{Type: "file", Path: t.TempDir()})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = b.Close() })

	roundTrip(t, a)
	roundTrip(t, b)
}

func TestNewTypes(t *testing.T) {
	tests := []struct {
		name string
		cfg  func(t *testing.T) config.Config
		want any
	}{
		{"memory", func(*testing.T) config.Config { return config.Config{} }, &providers.GoCache{}},
		{"badger", func(t *testing.T) config.Config { return config.Config{Type: "badger", Path: t.TempDir()} }, &providers.BadgerCache{}},
		{"redis", func(t *testing.T) config.Config {
			return config.Config{Type: "redis", RedisHost: miniredis.RunT(t).Addr()}
		}, &providers.RedisCache{}},
		{"valkey", func(t *testing.T) config.Config {
			return config.Config{Type: "valkey", RedisHost: miniredis.RunT(t).Addr(), RedisDB: 2}
		}, &providers.RedisCache{}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, err := cachego.New(t.Context(), tt.cfg(t))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })

			if reflect.TypeOf(c) != reflect.TypeOf(tt.want) {
				t.Fatalf("got %T, want %T", c, tt.want)
			}
			if c.GetConfig().Tracer == nil || c.GetConfig().CTX == nil {
				t.Fatal("tracer or context not set")
			}
			roundTrip(t, c)
		})
	}
}

func TestNewErrors(t *testing.T) {
	tests := []struct {
		name string
		cfg  config.Config
	}{
		{"unknown type", config.Config{Type: "memcached"}},
		{"bad expiration", config.Config{Type: "memory", Expiration: "soon"}},
		{"unreachable server", config.Config{Type: "valkey", RedisHost: "127.0.0.1:1"}},
		{"bad badger path", config.Config{Type: "badger", Path: "/dev/null/nope"}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetGlobals(t)
			cachego.CacheInstance = nil
			before := config.DefaultConfig

			c, err := cachego.New(t.Context(), tt.cfg)
			if err == nil || c != nil {
				t.Fatalf("New = (%v, %v), want an error and no instance", c, err)
			}
			if !reflect.DeepEqual(config.DefaultConfig, before) || cachego.CacheInstance != nil {
				t.Error("a failed New changed package state")
			}
		})
	}
}

// Run with -race: New must not share anything between calls.
func TestNewConcurrent(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 8 {
		wg.Go(func() {
			cfg := config.Config{Type: "memory", Expiration: "1m"}
			if i%2 == 0 {
				cfg = config.Config{Type: "badger", Path: t.TempDir()}
			}

			c, err := cachego.New(t.Context(), cfg)
			if err != nil {
				t.Error(err)
				return
			}
			defer func() { _ = c.Close() }()

			if err := c.Set("k", []byte("v")); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestDefaultsReturnsAFreshCopy(t *testing.T) {
	d := config.Defaults()
	d.Path = "/changed"
	d.Type = "redis"

	if got := config.Defaults(); got.Path == "/changed" || got.Type != "memory" {
		t.Errorf("Defaults() shares state between calls: %+v", got)
	}
}
