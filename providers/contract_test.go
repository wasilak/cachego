package providers_test

import (
	"bytes"
	"fmt"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/wasilak/cachego/config"
	"github.com/wasilak/cachego/providers"
	"go.opentelemetry.io/otel"
)

// contractTTL is the TTL every contract provider is built with.
const contractTTL = 4 * time.Second

// provider is the part of cachego.CacheInterface the contract needs.
type provider interface {
	Get(cacheKey string) ([]byte, bool, error)
	Set(cacheKey string, item []byte) error
	GetItemTTL(cacheKey string) (time.Duration, bool, error)
	ExtendTTL(cacheKey string, item []byte) error
	GetConfig() config.Config
	Close() error
}

// factory builds an initialised provider. advance moves time forward
// by d: a real sleep, or a fake clock when the backend has one.
type factory func(t testing.TB) (p provider, advance func(d time.Duration))

// ttlFactory is a factory with a chosen TTL.
type ttlFactory func(t testing.TB, ttl time.Duration) (p provider, advance func(d time.Duration))

func testConfig(t testing.TB) config.Config { return testConfigTTL(t, contractTTL) }

func testConfigTTL(t testing.TB, ttl time.Duration) config.Config {
	return config.Config{
		CTX:    t.Context(),
		Tracer: otel.Tracer("test"),
		TTL:    ttl,
	}
}

func memoryFactory(t testing.TB) (provider, func(time.Duration)) {
	return memoryFactoryTTL(t, contractTTL)
}

func memoryFactoryTTL(t testing.TB, ttl time.Duration) (provider, func(time.Duration)) {
	c := &providers.GoCache{Config: testConfigTTL(t, ttl)}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	return c, time.Sleep
}

func badgerFactory(t testing.TB) (provider, func(time.Duration)) {
	return badgerFactoryTTL(t, contractTTL)
}

func badgerFactoryTTL(t testing.TB, ttl time.Duration) (provider, func(time.Duration)) {
	c := &providers.BadgerCache{Path: t.TempDir(), Config: testConfigTTL(t, ttl)}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Cache.Close() })
	return c, time.Sleep
}

func miniredisFactory(t testing.TB) (provider, func(time.Duration)) {
	return miniredisFactoryTTL(t, contractTTL)
}

func miniredisFactoryTTL(t testing.TB, ttl time.Duration) (provider, func(time.Duration)) {
	mr := miniredis.RunT(t)
	c := &providers.RedisCache{Address: mr.Addr(), Config: testConfigTTL(t, ttl)}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Cache.Close() })
	return c, mr.FastForward
}

// serverFactory runs the contract against a real Redis or Valkey server.
// The test is skipped when the environment variable is not set.
func serverFactory(envName string) ttlFactory {
	return func(t testing.TB, ttl time.Duration) (provider, func(time.Duration)) {
		addr := os.Getenv(envName)
		if addr == "" {
			t.Skipf("%s is not set", envName)
		}
		c := &providers.RedisCache{Address: addr, Config: testConfigTTL(t, ttl)}
		if err := c.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { c.Cache.Close() })
		if err := c.Cache.Ping(t.Context()).Err(); err != nil {
			t.Fatalf("cannot reach %s=%s: %v", envName, addr, err)
		}
		return c, time.Sleep
	}
}

var factories = []struct {
	name string
	new  ttlFactory
}{
	{"memory", memoryFactoryTTL},
	{"badger", badgerFactoryTTL},
	{"miniredis", miniredisFactoryTTL},
	{"redis", serverFactory("CACHEGO_TEST_REDIS_ADDR")},
	{"valkey", serverFactory("CACHEGO_TEST_VALKEY_ADDR")},
}

// TestProviderContract runs the same behaviour checks on every provider.
func TestProviderContract(t *testing.T) {
	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			runContract(t, func(t testing.TB) (provider, func(time.Duration)) { return f.new(t, contractTTL) })
		})
	}
}

// TestSubSecondTTL checks that a TTL below one second is honoured to the millisecond:
// an item must stay readable until its TTL has passed, and not expire up to 1s early.
func TestSubSecondTTL(t *testing.T) {
	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			p, advance := f.new(t, time.Second)
			key := uniqueKey(t, "sub")
			if err := p.Set(key, []byte("v")); err != nil {
				t.Fatal(err)
			}
			var elapsed time.Duration
			for _, at := range []time.Duration{100, 400, 600, 700, 900} {
				at *= time.Millisecond
				advance(at - elapsed)
				elapsed = at
				if _, found, err := p.Get(key); err != nil || !found {
					t.Fatalf("Get after %v = (found=%v, err=%v), want found", at, found, err)
				}
				if ttl, found, err := p.GetItemTTL(key); err != nil || !found || ttl <= 0 {
					t.Fatalf("GetItemTTL after %v = (%v, %v, %v), want a positive TTL", at, ttl, found, err)
				}
			}
			advance(300 * time.Millisecond)
			if _, found, err := p.Get(key); err != nil || found {
				t.Fatalf("Get after 1.2s = (found=%v, err=%v), want miss", found, err)
			}
		})
	}
}

// TestZeroTTL checks that a TTL of 0 means "no expiry" on every provider.
func TestZeroTTL(t *testing.T) {
	for _, f := range factories {
		t.Run(f.name, func(t *testing.T) {
			t.Parallel()
			p, advance := f.new(t, 0)
			key := uniqueKey(t, "zero")
			if err := p.Set(key, []byte("v")); err != nil {
				t.Fatal(err)
			}
			advance(1500 * time.Millisecond)
			if _, found, err := p.Get(key); err != nil || !found {
				t.Fatalf("Get = (found=%v, err=%v), want found: TTL 0 means no expiry", found, err)
			}
			if ttl, found, err := p.GetItemTTL(key); err != nil || !found || ttl != 0 {
				t.Fatalf("GetItemTTL = (%v, %v, %v), want (0, true, nil) for an item without expiry", ttl, found, err)
			}
		})
	}
}

// uniqueKey keeps runs apart when the server is shared.
func uniqueKey(t testing.TB, name string) string {
	return fmt.Sprintf("cachego-test:%d:%s", time.Now().UnixNano(), name)
}

func runContract(t *testing.T, newProvider factory) {
	t.Run("GetConfig", func(t *testing.T) {
		p, _ := newProvider(t)
		if got := p.GetConfig().TTL; got != contractTTL {
			t.Fatalf("TTL = %v, want %v", got, contractTTL)
		}
	})

	t.Run("Miss", func(t *testing.T) {
		p, _ := newProvider(t)
		val, found, err := p.Get(uniqueKey(t, "missing"))
		if err != nil || found || len(val) != 0 {
			t.Fatalf("Get = (%q, %v, %v), want empty miss", val, found, err)
		}
	})

	t.Run("SetGet", func(t *testing.T) {
		p, _ := newProvider(t)
		key := uniqueKey(t, "k")
		if err := p.Set(key, []byte("hello")); err != nil {
			t.Fatal(err)
		}
		val, found, err := p.Get(key)
		if err != nil || !found || string(val) != "hello" {
			t.Fatalf("Get = (%q, %v, %v)", val, found, err)
		}
	})

	t.Run("Overwrite", func(t *testing.T) {
		p, _ := newProvider(t)
		key := uniqueKey(t, "k")
		for _, v := range []string{"one", "two"} {
			if err := p.Set(key, []byte(v)); err != nil {
				t.Fatal(err)
			}
		}
		val, _, _ := p.Get(key)
		if string(val) != "two" {
			t.Fatalf("got %q, want two", val)
		}
	})

	t.Run("KeysAreIndependent", func(t *testing.T) {
		p, _ := newProvider(t)
		keys := []string{"a", "a_content", "a_ttl", "a b", "klucz-zażółć", "x:y/z"}
		prefix := uniqueKey(t, "fixed")
		for _, k := range keys {
			if err := p.Set(prefix+k, []byte("v-"+k)); err != nil {
				t.Fatal(err)
			}
		}
		for _, k := range keys {
			val, found, err := p.Get(prefix + k)
			if err != nil || !found || string(val) != "v-"+k {
				t.Fatalf("key %q: Get = (%q, %v, %v)", k, val, found, err)
			}
		}
	})

	t.Run("BinaryValue", func(t *testing.T) {
		p, _ := newProvider(t)
		key := uniqueKey(t, "bin")
		want := make([]byte, 1<<20)
		for i := range want {
			want[i] = byte(i)
		}
		if err := p.Set(key, want); err != nil {
			t.Fatal(err)
		}
		got, found, err := p.Get(key)
		if err != nil || !found || !bytes.Equal(got, want) {
			t.Fatalf("round trip failed: found=%v err=%v equal=%v", found, err, bytes.Equal(got, want))
		}
	})

	t.Run("Close", func(t *testing.T) {
		p, _ := newProvider(t)
		if err := p.Close(); err != nil {
			t.Fatalf("Close() error = %v", err)
		}
		if err := p.Close(); err != nil {
			t.Fatalf("second Close() error = %v, want nil (Close is idempotent)", err)
		}
	})

	t.Run("EmptyValue", func(t *testing.T) {
		p, _ := newProvider(t)
		key := uniqueKey(t, "empty")
		if err := p.Set(key, []byte{}); err != nil {
			t.Fatal(err)
		}
		got, found, err := p.Get(key)
		if err != nil || !found || len(got) != 0 {
			t.Fatalf("Get = (%q, %v, %v), want an empty value that is found", got, found, err)
		}
	})

	t.Run("ExtendTTLMissingKeyStoresValue", func(t *testing.T) {
		p, _ := newProvider(t)
		key := uniqueKey(t, "extend-missing")
		if err := p.ExtendTTL(key, []byte("v")); err != nil {
			t.Fatal(err)
		}
		got, found, err := p.Get(key)
		if err != nil || !found || string(got) != "v" {
			t.Fatalf("Get after ExtendTTL on a missing key = (%q, %v, %v), want the value stored", got, found, err)
		}
	})

	t.Run("GetItemTTL", func(t *testing.T) {
		p, _ := newProvider(t)
		key := uniqueKey(t, "ttl")
		if err := p.Set(key, []byte("v")); err != nil {
			t.Fatal(err)
		}
		ttl, found, err := p.GetItemTTL(key)
		if err != nil || !found {
			t.Fatalf("GetItemTTL = (%v, %v, %v)", ttl, found, err)
		}
		if ttl <= 0 || ttl > contractTTL {
			t.Fatalf("ttl = %v, want in (0, %v]", ttl, contractTTL)
		}
	})

	t.Run("GetItemTTLMissingKey", func(t *testing.T) {
		p, _ := newProvider(t)
		ttl, found, err := p.GetItemTTL(uniqueKey(t, "nottl"))
		if err != nil || found || ttl != 0 {
			t.Fatalf("GetItemTTL on missing key = (%v, %v, %v), want (0, false, nil)", ttl, found, err)
		}
	})

	t.Run("Expiry", func(t *testing.T) {
		t.Parallel()
		p, advance := newProvider(t)
		key := uniqueKey(t, "exp")
		if err := p.Set(key, []byte("v")); err != nil {
			t.Fatal(err)
		}
		advance(contractTTL + 500*time.Millisecond)
		_, found, err := p.Get(key)
		if err != nil || found {
			t.Fatalf("Get after expiry = (found=%v, err=%v), want miss", found, err)
		}
	})

	t.Run("ExtendTTL", func(t *testing.T) {
		t.Parallel()
		p, advance := newProvider(t)
		key := uniqueKey(t, "ext")
		if err := p.Set(key, []byte("v")); err != nil {
			t.Fatal(err)
		}
		advance(2 * time.Second)
		if err := p.ExtendTTL(key, []byte("v")); err != nil {
			t.Fatal(err)
		}
		ttl, found, err := p.GetItemTTL(key)
		if err != nil || !found {
			t.Fatalf("GetItemTTL = (%v, %v, %v)", ttl, found, err)
		}
		// Without the extension only about 2s would be left.
		if ttl < 3500*time.Millisecond {
			t.Fatalf("ttl after extend = %v, want about %v", ttl, contractTTL)
		}
		// 2s + 2.5s is past the original expiry, so the key lives only if extended.
		advance(2500 * time.Millisecond)
		if _, found, _ := p.Get(key); !found {
			t.Fatal("key expired although TTL was extended")
		}
	})

	t.Run("Concurrent", func(t *testing.T) {
		p, _ := newProvider(t)
		var wg sync.WaitGroup
		for i := range 8 {
			wg.Go(func() {
				for j := range 20 {
					key := uniqueKey(t, fmt.Sprintf("c%d-%d", i, j))
					want := []byte(key)
					if err := p.Set(key, want); err != nil {
						t.Error(err)
						return
					}
					got, found, err := p.Get(key)
					if err != nil || !found || !bytes.Equal(got, want) {
						t.Errorf("Get(%s) = (%q, %v, %v)", key, got, found, err)
						return
					}
				}
			})
		}
		wg.Wait()
	})
}
