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

// instanceMu guards writes to CacheInstance and config.DefaultConfig and reads through
// GetCacheInstance and GetDefaultConfig.
var instanceMu sync.RWMutex

// GetCacheInstance returns CacheInstance and is safe to call while CacheInit runs in another
// goroutine. Reading the CacheInstance variable directly is not synchronised with CacheInit.
func GetCacheInstance() CacheInterface {
	instanceMu.RLock()
	defer instanceMu.RUnlock()

	return CacheInstance
}

// GetDefaultConfig returns config.DefaultConfig and is safe to call while CacheInit runs in
// another goroutine. Reading the config.DefaultConfig variable directly is not synchronised.
func GetDefaultConfig() config.Config {
	instanceMu.RLock()
	defer instanceMu.RUnlock()

	return config.DefaultConfig
}

// setCacheInstance replaces CacheInstance under the write lock.
func setCacheInstance(instance CacheInterface) {
	instanceMu.Lock()
	defer instanceMu.Unlock()

	CacheInstance = instance
}

// resolve merges cfg into a copy of base and checks the result. It changes no package state.
func resolve(ctx context.Context, base, cfg config.Config) (config.Config, error) {
	merged := base
	if err := mergo.Merge(&merged, cfg, mergo.WithOverride); err != nil {
		return config.Config{}, err
	}

	ttl, err := time.ParseDuration(merged.Expiration)
	if err != nil {
		return config.Config{}, err
	}

	// "0s" is allowed and means no expiry; a negative value has no meaning.
	if ttl < 0 {
		return config.Config{}, fmt.Errorf("expiration %q is negative: use a positive duration, or 0s for no expiry", merged.Expiration)
	}

	switch merged.Type {
	case "memory", "file", "badger", "redis", "valkey":
	default:
		return config.Config{}, fmt.Errorf("unknown cache type %q: use memory, file, badger, redis or valkey", merged.Type)
	}

	merged.CTX = ctx
	merged.TTL = ttl

	return merged, nil
}

// start creates the provider for a resolved config and initialises it. It changes no package state.
func start(cfg config.Config) (CacheInterface, error) {
	var instance CacheInterface

	switch cfg.Type {
	case "memory":
		cfg.Tracer = otel.Tracer("GoCache")
		instance = &providers.GoCache{Config: cfg}

	case "file", "badger":
		cfg.Tracer = otel.Tracer("FileCache")
		instance = &providers.BadgerCache{Path: cfg.Path, Config: cfg}

	case "redis", "valkey":
		cfg.Tracer = otel.Tracer("RedisCache") // Valkey is wire compatible, so it shares this provider
		instance = &providers.RedisCache{Address: cfg.RedisHost, DB: cfg.RedisDB, Config: cfg}
	}

	if err := instance.Init(); err != nil {
		return nil, err
	}

	return instance, nil
}

// New creates a cache from cfg and keeps no state: it starts from config.Defaults(), not from
// config.DefaultConfig, and it does not touch CacheInstance or close any other instance. Every
// call gives an independent cache, so use it when you need more than one, or when the cache
// should not be a package variable. The caller owns the result and should call Close.
func New(ctx context.Context, cfg config.Config) (CacheInterface, error) {
	_, span := otel.Tracer("Cache").Start(ctx, "New")
	defer span.End()

	resolved, err := resolve(ctx, config.Defaults(), cfg)
	if err != nil {
		return nil, err
	}

	return start(resolved)
}

// The function `CacheInit` initializes and returns a cache instance based on the provided
// configuration. It closes the instance from the previous call first, so keep using the returned
// instance and not an older one. If the new instance fails to start, CacheInstance is nil, the
// old instance stays closed and config.DefaultConfig keeps its previous value.
// ctx is used while the cache starts and for tracing. For Redis and Valkey, cancelling it later
// does not stop Get and Set.
// It keeps package level state (CacheInstance and config.DefaultConfig); see New for a version without.
func CacheInit(ctx context.Context, cacheConfig config.Config) (CacheInterface, error) {
	_, span := otel.Tracer("Cache").Start(ctx, "CacheInit")
	defer span.End()

	// CacheInit changes package level state, so calls must not overlap.
	initMu.Lock()
	defer initMu.Unlock()

	// Resolve into a copy first: a failed call must not leave a bad value in config.DefaultConfig.
	merged, err := resolve(ctx, config.DefaultConfig, cacheConfig)
	if err != nil {
		return nil, err
	}

	// Close the previous instance before the new one starts: Badger holds a directory lock,
	// so a second instance on the same path could not open. The old instance is unusable from here on.
	if prev := GetCacheInstance(); prev != nil {
		if err := prev.Close(); err != nil {
			slog.WarnContext(ctx, "failed to close the previous cache instance", slog.Any("error", err))
		}

		setCacheInstance(nil)
	}

	instance, err := start(merged)
	if err != nil {
		return nil, err
	}

	// Only a successful start updates the defaults: a failed call must leave them as they were.
	instanceMu.Lock()
	config.DefaultConfig = merged
	CacheInstance = instance
	instanceMu.Unlock()

	return instance, nil
}
