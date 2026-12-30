package config

import (
	"context"
	"crypto/tls"
	"time"

	"go.opentelemetry.io/otel/trace"
)

// The `Config` type represents the configuration for a cache in Go, including the type,
// expiration, Redis host, Redis database, and path.
// @property {string} Type - The "Type" property is used to specify the type of cache to be used. It
// can be "memory", "file" (or "badger"), "redis" or "valkey". Valkey is wire compatible with
// Redis, so "valkey" uses the same provider as "redis".
// @property {string} Expiration - The "Expiration" property in the Config struct represents the
// duration for which the cache entries will be considered valid before they expire. It is typically
// specified as a string in a time format, such as "1h" for 1 hour, "30m" for 30 minutes, or
// @property {string} RedisHost - The RedisHost property is used to specify the host address of the
// Redis server that the cache will connect to.
// @property {int} RedisDB - RedisDB is an integer property that represents the database number to be
// used for caching in Redis.
// @property {string} RedisPassword - The password for Redis AUTH. Empty means no authentication.
// @property {*tls.Config} RedisTLS - When set, the Redis or Valkey connection uses TLS with this
// configuration. Nil means a plain connection.
// @property {string} Path - The `Path` property is a string that represents the file path where the
// cache data will be stored.
type Config struct {
	Type       string
	Expiration string
	RedisHost  string
	RedisDB    int
	// RedisPassword is sent with AUTH. Empty means no authentication.
	RedisPassword string
	// RedisTLS enables TLS for Redis and Valkey when non-nil.
	RedisTLS *tls.Config
	Path     string
	TTL      time.Duration
	Tracer   trace.Tracer
	CTX      context.Context
}

// Defaults returns the built-in default configuration as a new value each time.
// Unlike DefaultConfig it is never changed by CacheInit.
func Defaults() Config {
	return Config{
		CTX:        context.Background(),
		Type:       "memory",
		Expiration: "10m",
		RedisHost:  "127.0.0.1:6379",
		RedisDB:    0,
		Path:       "/tmp/cachego",
	}
}

// DefaultConfig is the configuration that CacheInit starts from. CacheInit stores the values
// of each successful call in it, so later calls inherit them. Use Defaults, or New, to avoid that.
var DefaultConfig = Defaults()
