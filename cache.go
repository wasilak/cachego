package cachego

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"dario.cat/mergo"
	"github.com/wasilak/cachego/config"
	"github.com/wasilak/cachego/providers"
	"go.opentelemetry.io/otel"
)

// The above code defines a CacheInterface type in Go that represents a cache with methods for
// initialization, getting and setting items, and managing item time-to-live (TTL).
// @property {error} Init - The Init method is used to initialize the cache. It can be used to set up
// any necessary data structures or connections required for caching.
// @property Get - The Get method retrieves an item from the cache based on the provided cache key. It
// returns the item, a boolean indicating whether the item was found in the cache, and an error if any
// occurred.
// @property {error} Set - The Set method is used to store an item in the cache. It takes a cacheKey
// string as the identifier for the item and the item itself as the value to be stored in the cache.
// @property GetItemTTL - GetItemTTL is a method that retrieves the time-to-live (TTL) value for a
// specific item in the cache. The TTL represents the amount of time that the item will remain in the
// cache before it expires and is automatically removed. The method returns the TTL value as a
// time.Duration,
// @property {error} ExtendTTL - ExtendTTL is a method that extends the time to live (TTL) of a cached
// item. It takes a cacheKey string and an item interface as parameters. The cacheKey is used to
// identify the cached item, and the item is the updated value that will be stored in the cache.
type CacheInterface interface {
	Init() error
	Get(cacheKey string) ([]byte, bool, error)
	GetConfig() config.Config
	Set(cacheKey string, item []byte) error
	GetItemTTL(cacheKey string) (time.Duration, bool, error)
	ExtendTTL(cacheKey string, item []byte) error
	// Close releases what Init acquired: the Badger directory lock or the Redis connections.
	// It is safe to call more than once.
	Close() error
}

// The line `var CacheInstance CacheInterface` is declaring a variable named `CacheInstance` of type
// `CacheInterface`. This variable will be used to store an instance of a cache that implements the
// `CacheInterface` interface.
var CacheInstance CacheInterface

// initMu serialises CacheInit.
var initMu sync.Mutex

// The function `CacheInit` initializes and returns a cache instance based on the provided
// configuration. It closes the instance from the previous call first, so keep using the returned
// instance and not an older one. If the new instance fails to start, CacheInstance is nil.
func CacheInit(ctx context.Context, cacheConfig config.Config) (CacheInterface, error) {
	tracer := otel.Tracer("Cache")
	_, span := tracer.Start(ctx, "CacheInit")
	defer span.End()

	// CacheInit changes package level state, so calls must not overlap.
	initMu.Lock()
	defer initMu.Unlock()

	// Merge into a copy and validate it first: a failed call must not leave
	// a bad value in config.DefaultConfig for the next call.
	merged := config.DefaultConfig
	if err := mergo.Merge(&merged, cacheConfig, mergo.WithOverride); err != nil {
		return nil, err
	}

	ttl, err := time.ParseDuration(merged.Expiration)
	if err != nil {
		return nil, err
	}

	switch merged.Type {
	case "memory", "file", "badger", "redis", "valkey":
	default:
		return nil, fmt.Errorf("unknown cache type %q: use memory, file, badger, redis or valkey", merged.Type)
	}

	merged.CTX = ctx
	merged.TTL = ttl
	config.DefaultConfig = merged

	// Close the previous instance before the new one starts: Badger holds a directory lock,
	// so a second instance on the same path could not open. The old instance is unusable from here on.
	if CacheInstance != nil {
		if err := CacheInstance.Close(); err != nil {
			slog.WarnContext(ctx, "failed to close the previous cache instance", slog.Any("error", err))
		}

		CacheInstance = nil
	}

	switch config.DefaultConfig.Type {
	case "memory":
		{
			config.DefaultConfig.Tracer = otel.Tracer("GoCache")
			CacheInstance = &providers.GoCache{
				Config: config.DefaultConfig,
			}
		}

	case "file", "badger":
		{
			config.DefaultConfig.Tracer = otel.Tracer("FileCache")
			CacheInstance = &providers.BadgerCache{
				Path:   config.DefaultConfig.Path,
				Config: config.DefaultConfig,
			}
		}

	case "redis", "valkey":
		{
			config.DefaultConfig.Tracer = otel.Tracer("RedisCache") // Valkey is wire compatible, so it shares this provider
			CacheInstance = &providers.RedisCache{
				Address: config.DefaultConfig.RedisHost,
				DB:      config.DefaultConfig.RedisDB,
				Config:  config.DefaultConfig,
			}
		}

	}

	if err := CacheInstance.Init(); err != nil {
		CacheInstance = nil
		return nil, err
	}

	return CacheInstance, nil
}
