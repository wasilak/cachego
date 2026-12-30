package cachego_test

import (
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
	"github.com/wasilak/cachego/providers"
)

// resetGlobals restores the package level state CacheInit changes.
// Tests that call CacheInit must not run in parallel.
func resetGlobals(t *testing.T) {
	t.Helper()
	savedConfig := config.DefaultConfig
	savedInstance := cachego.CacheInstance
	t.Cleanup(func() {
		config.DefaultConfig = savedConfig
		cachego.CacheInstance = savedInstance
	})
}

func roundTrip(t *testing.T, c cachego.CacheInterface) {
	t.Helper()
	if err := c.Set("k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	val, found, err := c.Get("k")
	if err != nil || !found || string(val) != "v" {
		t.Fatalf("Get = (%q, %v, %v)", val, found, err)
	}
}

func TestCacheInit(t *testing.T) {
	tests := []struct {
		name   string
		cfg    func(t *testing.T) config.Config
		assert func(t *testing.T, c cachego.CacheInterface)
	}{
		{
			name: "memory",
			cfg:  func(*testing.T) config.Config { return config.Config{Type: "memory"} },
			assert: func(t *testing.T, c cachego.CacheInterface) {
				if _, ok := c.(*providers.GoCache); !ok {
					t.Fatalf("got %T, want *providers.GoCache", c)
				}
			},
		},
		{
			name: "file",
			cfg: func(t *testing.T) config.Config {
				return config.Config{Type: "file", Path: t.TempDir()}
			},
			assert: assertBadger,
		},
		{
			name: "badger",
			cfg: func(t *testing.T) config.Config {
				return config.Config{Type: "badger", Path: t.TempDir()}
			},
			assert: assertBadger,
		},
		{
			name: "redis",
			cfg: func(t *testing.T) config.Config {
				return config.Config{Type: "redis", RedisHost: miniredis.RunT(t).Addr()}
			},
			assert: assertRedis,
		},
		{
			name: "valkey",
			cfg: func(t *testing.T) config.Config {
				return config.Config{Type: "valkey", RedisHost: miniredis.RunT(t).Addr(), RedisDB: 2}
			},
			assert: func(t *testing.T, c cachego.CacheInterface) {
				assertRedis(t, c)
				if db := c.(*providers.RedisCache).DB; db != 2 {
					t.Fatalf("DB = %d, want 2", db)
				}
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			resetGlobals(t)
			c, err := cachego.CacheInit(t.Context(), tt.cfg(t))
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { closeCache(c) })
			tt.assert(t, c)
			if cachego.CacheInstance != c {
				t.Fatal("CacheInstance is not the returned cache")
			}
			if c.GetConfig().Tracer == nil || c.GetConfig().CTX == nil {
				t.Fatal("tracer or context not set")
			}
			roundTrip(t, c)
		})
	}
}

func assertBadger(t *testing.T, c cachego.CacheInterface) {
	t.Helper()
	b, ok := c.(*providers.BadgerCache)
	if !ok {
		t.Fatalf("got %T, want *providers.BadgerCache", c)
	}
	if b.Cache == nil {
		t.Fatal("badger was not initialised")
	}
}

func assertRedis(t *testing.T, c cachego.CacheInterface) {
	t.Helper()
	r, ok := c.(*providers.RedisCache)
	if !ok {
		t.Fatalf("got %T, want *providers.RedisCache", c)
	}
	if r.Cache == nil {
		t.Fatal("redis client was not initialised")
	}
}

func closeCache(c cachego.CacheInterface) {
	switch p := c.(type) {
	case *providers.BadgerCache:
		if p.Cache != nil {
			p.Cache.Close()
		}
	case *providers.RedisCache:
		if p.Cache != nil {
			p.Cache.Close()
		}
	}
}

func TestCacheInitTTLFromExpiration(t *testing.T) {
	resetGlobals(t)
	c, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory", Expiration: "90s"})
	if err != nil {
		t.Fatal(err)
	}
	if got := c.GetConfig().TTL; got != 90*time.Second {
		t.Fatalf("TTL = %v, want 90s", got)
	}
}

func TestCacheInitDefaults(t *testing.T) {
	resetGlobals(t)
	c, err := cachego.CacheInit(t.Context(), config.Config{})
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := c.(*providers.GoCache); !ok {
		t.Fatalf("empty config gave %T, want memory", c)
	}
	if got := c.GetConfig().TTL; got != 10*time.Minute {
		t.Fatalf("default TTL = %v, want 10m", got)
	}
}

func TestCacheInitInvalidExpiration(t *testing.T) {
	resetGlobals(t)
	before := cachego.CacheInstance
	c, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory", Expiration: "soon"})
	if err == nil || c != nil {
		t.Fatalf("CacheInit = (%v, %v), want error", c, err)
	}
	if cachego.CacheInstance != before {
		t.Fatal("CacheInstance changed on failure")
	}
}

// A failed call must not change config.DefaultConfig, otherwise every later call fails too.
func TestCacheInitInvalidExpirationDoesNotPoisonDefaults(t *testing.T) {
	resetGlobals(t)
	before := config.DefaultConfig
	if _, err := cachego.CacheInit(t.Context(), config.Config{Expiration: "soon", Path: "/leak"}); err == nil {
		t.Fatal("expected an error for an invalid Expiration")
	}
	if config.DefaultConfig.Expiration != before.Expiration || config.DefaultConfig.Path != before.Path {
		t.Fatalf("failed call changed DefaultConfig: expiration=%q path=%q", config.DefaultConfig.Expiration, config.DefaultConfig.Path)
	}
	if _, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory"}); err != nil {
		t.Fatalf("a later call must not inherit the bad value: %v", err)
	}
}

// Run with -race: CacheInit writes package level state.
func TestCacheInitConcurrent(t *testing.T) {
	resetGlobals(t)
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() {
			if _, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory", Expiration: "1m"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
}

func TestCacheInitMergeBehaviour(t *testing.T) {
	t.Run("overrides only non-zero fields", func(t *testing.T) {
		resetGlobals(t)
		_, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory", Path: "/custom"})
		if err != nil {
			t.Fatal(err)
		}
		d := config.DefaultConfig
		if d.Path != "/custom" {
			t.Errorf("Path = %q, want /custom", d.Path)
		}
		if d.RedisHost != "127.0.0.1:6379" || d.Expiration != "10m" {
			t.Errorf("defaults lost: host=%q expiration=%q", d.RedisHost, d.Expiration)
		}
	})

	t.Run("context is the one passed in", func(t *testing.T) {
		resetGlobals(t)
		c, err := cachego.CacheInit(t.Context(), config.Config{Type: "memory"})
		if err != nil {
			t.Fatal(err)
		}
		if c.GetConfig().CTX != t.Context() {
			t.Fatal("CTX is not the context given to CacheInit")
		}
	})

	t.Run("values persist between calls", func(t *testing.T) {
		resetGlobals(t)
		cachego.CacheInit(t.Context(), config.Config{Type: "memory", Expiration: "1m"})
		c, _ := cachego.CacheInit(t.Context(), config.Config{Type: "memory"})
		if got := c.GetConfig().TTL; got != time.Minute {
			t.Fatalf("TTL = %v, want 1m kept from the first call", got)
		}
	})

	t.Run("zero value cannot reset an override", func(t *testing.T) {
		resetGlobals(t)
		cachego.CacheInit(t.Context(), config.Config{Type: "memory", RedisDB: 5})
		cachego.CacheInit(t.Context(), config.Config{Type: "memory", RedisDB: 0})
		if config.DefaultConfig.RedisDB != 5 {
			t.Fatalf("RedisDB = %d, want 5 (mergo skips zero values)", config.DefaultConfig.RedisDB)
		}
	})
}

func TestCacheInitBadgerFailureReturnsError(t *testing.T) {
	resetGlobals(t)
	cachego.CacheInstance = nil
	file := t.TempDir() + "/not-a-dir"
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := cachego.CacheInit(t.Context(), config.Config{Type: "file", Path: file})
	if err == nil {
		t.Fatal("CacheInit must return the Init error")
	}
	if c != nil {
		t.Fatalf("CacheInit returned a half-initialised instance: %T", c)
	}
	if cachego.CacheInstance != nil {
		t.Fatalf("CacheInstance left half-initialised: %T", cachego.CacheInstance)
	}
}

// An unknown type is an error for the caller, not the end of the process, and it changes nothing.
func TestCacheInitUnknownTypeReturnsError(t *testing.T) {
	resetGlobals(t)
	cachego.CacheInstance = nil
	before := config.DefaultConfig

	c, err := cachego.CacheInit(t.Context(), config.Config{Type: "memcached"})
	if err == nil || c != nil {
		t.Fatalf("CacheInit = (%v, %v), want an error", c, err)
	}
	if !strings.Contains(err.Error(), "memcached") {
		t.Errorf("error does not name the type: %v", err)
	}
	if cachego.CacheInstance != nil {
		t.Errorf("CacheInstance = %T, want nil", cachego.CacheInstance)
	}
	if config.DefaultConfig.Type != before.Type {
		t.Errorf("failed call changed DefaultConfig.Type to %q", config.DefaultConfig.Type)
	}
}

// A redis/valkey server that does not answer is reported by CacheInit.
func TestCacheInitRedisUnreachableReturnsError(t *testing.T) {
	resetGlobals(t)
	cachego.CacheInstance = nil

	c, err := cachego.CacheInit(t.Context(), config.Config{Type: "valkey", RedisHost: "127.0.0.1:1"})
	if err == nil || c != nil {
		t.Fatalf("CacheInit = (%v, %v), want an error", c, err)
	}
	if cachego.CacheInstance != nil {
		t.Errorf("CacheInstance = %T, want nil", cachego.CacheInstance)
	}
}
