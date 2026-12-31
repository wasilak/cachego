package cachego_test

import (
	"context"
	"fmt"

	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
)

func ExampleTyped_GetOrLoad() {
	ctx := context.Background()

	cache, _ := cachego.New(ctx, config.Config{Type: "memory", Expiration: "1m"})
	defer cache.Close()

	names := cachego.NewTyped[string](cache)
	load := func(context.Context) (string, error) {
		fmt.Println("loading")
		return "Ada", nil
	}

	first, _ := names.GetOrLoad(ctx, "user:1", load)
	second, _ := names.GetOrLoad(ctx, "user:1", load)
	fmt.Println(first, second)

	// Output:
	// loading
	// Ada Ada
}
