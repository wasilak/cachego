package cachego_test

import (
	"testing"

	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
)

func BenchmarkCacheInitMemory(b *testing.B) {
	saved := config.DefaultConfig
	b.Cleanup(func() { config.DefaultConfig = saved })
	for b.Loop() {
		if _, err := cachego.CacheInit(b.Context(), config.Config{Type: "memory"}); err != nil {
			b.Fatal(err)
		}
	}
}
