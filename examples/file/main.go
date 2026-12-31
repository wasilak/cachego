// A cache on local disk (Badger) that survives a restart.
//
//	go run ./examples/file
//
// Run it twice: the second run finds the value written by the first.
package main

import (
	"context"
	"fmt"
	"log"
	"os"
	"path/filepath"

	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
)

func main() {
	ctx := context.Background()

	cache, err := cachego.New(ctx, config.Config{
		Type:       "file",
		Path:       filepath.Join(os.TempDir(), "cachego-example"),
		Expiration: "1h",
	})
	if err != nil {
		log.Fatal(err)
	}
	defer cache.Close() // releases the Badger directory lock

	value, found, err := cache.Get("greeting")
	if err != nil {
		log.Fatal(err)
	}

	if found {
		fmt.Printf("found: %s\n", value)
		return
	}

	fmt.Println("not found, storing it; run again")
	if err := cache.Set("greeting", []byte("hello from the previous run")); err != nil {
		log.Fatal(err)
	}
}
