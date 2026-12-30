# cachego

![GitHub tag (with filter)](https://img.shields.io/github/v/tag/wasilak/cachego) ![GitHub go.mod Go version (branch & subdirectory of monorepo)](https://img.shields.io/github/go-mod/go-version/wasilak/cachego/main) [![Go Reference](https://pkg.go.dev/badge/github.com/wasilak/cachego.svg)](https://pkg.go.dev/github.com/wasilak/cachego) [![Maintainability](https://api.codeclimate.com/v1/badges/e63630f860e23a082d99/maintainability)](https://codeclimate.com/github/wasilak/cachego/maintainability)

Multi-provider Caching library I've come up with in order unify my apps.

## Supported backends

| `Type`            | Backend                          | Settings used                       |
| ----------------- | -------------------------------- | ----------------------------------- |
| `memory`          | In-process memory (go-cache)     | `Expiration`                        |
| `file`, `badger`  | Local files (Badger)             | `Path`, `Expiration`                |
| `redis`           | Redis                            | `RedisHost`, `RedisDB`, `RedisPassword`, `RedisTLS`, `Expiration` |
| `valkey`          | Valkey (uses the Redis client)   | `RedisHost`, `RedisDB`, `RedisPassword`, `RedisTLS`, `Expiration` |

Example with Valkey:

```go
c, err := cachego.CacheInit(ctx, config.Config{
	Type:       "valkey",
	RedisHost:  "127.0.0.1:6379",
	Expiration: "10m",
})
if err != nil {
	log.Fatal(err)
}

_ = c.Set("key", []byte("value"))
value, found, err := c.Get("key")
```

## Several caches: `New`

`CacheInit` keeps its result in the package variable `cachego.CacheInstance`, and it remembers the settings of each call in `config.DefaultConfig`. It also closes the instance from the previous call. That suits an application with one cache.

`New` keeps no state. Every call gives an independent cache, built from the built-in defaults (`config.Defaults()`), and it does not close anything else. You own the result and close it yourself.

```go
sessions, err := cachego.New(ctx, config.Config{Type: "valkey", RedisHost: "valkey:6379", Expiration: "30m"})
if err != nil {
	log.Fatal(err)
}
defer sessions.Close()

local, err := cachego.New(ctx, config.Config{Type: "memory", Expiration: "1m"})
if err != nil {
	log.Fatal(err)
}
defer local.Close()
```

`New` returns the same errors as `CacheInit`, see below.

## Errors and closing

`CacheInit` returns an error when:

- `Type` is not one of the types above (it does not stop the process),
- `Expiration` is not a valid duration,
- the backend cannot start: Badger cannot open `Path`, or a Redis or Valkey server does not answer a ping within 5 seconds.

A call that fails because of the arguments (unknown `Type`, bad or negative `Expiration`) changes nothing: `CacheInstance` and `config.DefaultConfig` keep their old values.

Each `CacheInit` call closes the instance from the previous call first, because Badger allows only one open database per directory. Keep using the instance you got from the latest call. If the backend of the new call cannot start, `CacheInstance` is `nil`, the old instance stays closed, and `config.DefaultConfig` keeps its previous value. Only a call that succeeds updates `config.DefaultConfig`.

Several goroutines may call `CacheInit`, but read the current instance with `cachego.GetCacheInstance()`. Reading the `CacheInstance` variable directly is not synchronised with `CacheInit`. The same holds for `config.DefaultConfig`: use `cachego.GetDefaultConfig()` to read it.

## Expiration and context

`Expiration` is a Go duration such as `"1s"`, `"500ms"` or `"10m"`. It is honoured to the millisecond on every backend, so `"1s"` keeps an item readable for the full second. A negative value is an error. `"0s"` means no expiry. `GetItemTTL` then returns `0` with `found` set to `true`. For a missing key it returns `0` and `false` on every backend.

The `ctx` you pass to `New` or `CacheInit` is used while the cache starts (the Redis or Valkey ping, Badger open) and for tracing. Cancelling it afterwards does not break `Get`, `Set`, `GetItemTTL` or `ExtendTTL`: Redis and Valkey calls keep the values of `ctx`, but not its cancellation.

Call `Close` when you are done. It releases the Badger directory lock or the Redis connections, and it is safe to call twice. For `memory` it does nothing.

```go
defer c.Close()
```

## Tests

```sh
go test -race ./...
```

Redis and Valkey tests run against an in-memory fake by default. To run them against a real server, set the address:

```sh
docker run -d --rm -p 6379:6379 redis
docker run -d --rm -p 6380:6379 valkey/valkey
CACHEGO_TEST_REDIS_ADDR=127.0.0.1:6379 CACHEGO_TEST_VALKEY_ADDR=127.0.0.1:6380 go test ./providers/
```
