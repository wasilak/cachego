// Typed values, GetOrLoad and several independent caches, all in memory.
//
//	go run ./examples/typed
package main

import (
	"context"
	"fmt"
	"log"
	"sync/atomic"

	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
)

type User struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

func main() {
	ctx := context.Background()

	// New keeps no package state, so you can have as many caches as you need.
	cache, err := cachego.New(ctx, config.Config{Type: "memory", Expiration: "1m"})
	if err != nil {
		log.Fatal(err)
	}
	defer cache.Close()

	users := cachego.NewTyped[User](cache)

	var loads atomic.Int32
	load := func(context.Context) (User, error) {
		loads.Add(1) // stands for a database or an HTTP call
		return User{ID: 1, Name: "Ada"}, nil
	}

	for range 3 {
		user, err := users.GetOrLoad(ctx, "user:1", load)
		if err != nil {
			log.Fatal(err)
		}
		fmt.Printf("%+v\n", user)
	}

	fmt.Println("loader calls:", loads.Load()) // 1: the other two came from the cache
}
