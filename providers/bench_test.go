package providers_test

import (
	"slices"
	"testing"
)

func BenchmarkProviders(b *testing.B) {
	value := make([]byte, 256)
	for _, f := range factories {
		if !slices.Contains([]string{"memory", "badger", "miniredis"}, f.name) {
			continue // real servers are not part of the benchmarks
		}

		b.Run(f.name+"/Set", func(b *testing.B) {
			p, _ := f.new(b, contractTTL)
			for b.Loop() {
				if err := p.Set("key", value); err != nil {
					b.Fatal(err)
				}
			}
		})
		b.Run(f.name+"/Get", func(b *testing.B) {
			p, _ := f.new(b, contractTTL)
			if err := p.Set("key", value); err != nil {
				b.Fatal(err)
			}
			// The key has a TTL, so refresh it regularly to survive long -benchtime values.
			for i := 1; b.Loop(); i++ {
				if i%1024 == 0 {
					if err := p.Set("key", value); err != nil {
						b.Fatal(err)
					}
				}

				if _, found, err := p.Get("key"); err != nil || !found {
					b.Fatalf("found=%v err=%v", found, err)
				}
			}
		})
	}
}
