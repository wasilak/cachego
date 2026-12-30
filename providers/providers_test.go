package providers_test

import (
	"bytes"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	badger "github.com/dgraph-io/badger/v4"
	"github.com/wasilak/cachego/providers"
)

func TestBadgerPersistsAcrossReopen(t *testing.T) {
	dir := t.TempDir()
	first := &providers.BadgerCache{Path: dir, Config: testConfig(t)}
	if err := first.Init(); err != nil {
		t.Fatal(err)
	}
	if err := first.Set("k", []byte("persisted")); err != nil {
		t.Fatal(err)
	}
	if err := first.Cache.Close(); err != nil {
		t.Fatal(err)
	}

	second := &providers.BadgerCache{Path: dir, Config: testConfig(t)}
	if err := second.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { second.Cache.Close() })

	val, found, err := second.Get("k")
	if err != nil || !found || string(val) != "persisted" {
		t.Fatalf("Get after reopen = (%q, %v, %v)", val, found, err)
	}
}

func TestBadgerInitFailsOnBadPath(t *testing.T) {
	file := t.TempDir() + "/file"
	if err := writeFile(file); err != nil {
		t.Fatal(err)
	}
	c := &providers.BadgerCache{Path: file, Config: testConfig(t)}
	if err := c.Init(); err == nil {
		c.Cache.Close()
		t.Fatal("Init on a regular file should fail")
	}
}

func TestBadgerInitFailsWhenLocked(t *testing.T) {
	p, _ := badgerFactory(t)
	b := p.(*providers.BadgerCache)
	other := &providers.BadgerCache{Path: b.Path, Config: testConfig(t)}
	if err := other.Init(); err == nil {
		other.Cache.Close()
		t.Fatal("second Init on the same directory should fail")
	}
}

func TestBadgerExpiredKeyIsDeleted(t *testing.T) {
	p, advance := badgerFactory(t)
	b := p.(*providers.BadgerCache)
	if err := b.Set("gone", []byte("v")); err != nil {
		t.Fatal(err)
	}
	advance(contractTTL + 500*time.Millisecond)
	if _, found, _ := b.Get("gone"); found {
		t.Fatal("expired key reported as found")
	}
	err := b.Cache.View(func(txn *badger.Txn) error {
		for _, k := range []string{"gone_content", "gone_ttl"} {
			if _, err := txn.Get([]byte(k)); err != badger.ErrKeyNotFound {
				t.Errorf("%s still present (err=%v)", k, err)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}

func TestBadgerCorruptTTLReturnsError(t *testing.T) {
	p, _ := badgerFactory(t)
	b := p.(*providers.BadgerCache)
	err := b.Cache.Update(func(txn *badger.Txn) error {
		return txn.Set([]byte("bad_ttl"), []byte("not json"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := b.Get("bad"); err == nil || found {
		t.Fatalf("Get = (found=%v, err=%v), want error", found, err)
	}
	if _, _, err := b.GetItemTTL("bad"); err == nil {
		t.Fatal("GetItemTTL should return the decode error")
	}
}

func TestBadgerMissingContentReturnsError(t *testing.T) {
	p, _ := badgerFactory(t)
	b := p.(*providers.BadgerCache)
	if err := b.Set("half", []byte("v")); err != nil {
		t.Fatal(err)
	}
	err := b.Cache.Update(func(txn *badger.Txn) error {
		return txn.Delete([]byte("half_content"))
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, found, err := b.Get("half"); err == nil || found {
		t.Fatalf("Get = (found=%v, err=%v), want error", found, err)
	}
}

func TestGoCacheGetStoredNilBytes(t *testing.T) {
	p, _ := memoryFactory(t)
	if err := p.Set("nil", nil); err != nil {
		t.Fatal(err)
	}
	val, found, err := p.Get("nil")
	if err != nil || !found || len(val) != 0 {
		t.Fatalf("Get = (%q, %v, %v)", val, found, err)
	}
}

func TestRedisServerDown(t *testing.T) {
	mr := miniredis.RunT(t)
	c := &providers.RedisCache{Address: mr.Addr(), Config: testConfig(t)}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Cache.Close() })
	mr.Close()

	if _, _, err := c.Get("k"); err == nil {
		t.Error("Get should fail when the server is down")
	}
	if err := c.Set("k", []byte("v")); err == nil {
		t.Error("Set should fail when the server is down")
	}
	if _, found, err := c.GetItemTTL("k"); err == nil || found {
		t.Errorf("GetItemTTL = (found=%v, err=%v), want error", found, err)
	}
	if err := c.ExtendTTL("k", nil); err == nil {
		t.Error("ExtendTTL should fail when the server is down")
	}
}

func TestRedisStoresKeyWithTTL(t *testing.T) {
	mr := miniredis.RunT(t)
	c := &providers.RedisCache{Address: mr.Addr(), Config: testConfig(t)}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Cache.Close() })
	if err := c.Set("k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	if got := mr.TTL("k"); got != contractTTL {
		t.Fatalf("server TTL = %v, want %v", got, contractTTL)
	}
}

func TestRedisUsesConfiguredDB(t *testing.T) {
	mr := miniredis.RunT(t)
	c := &providers.RedisCache{Address: mr.Addr(), DB: 3, Config: testConfig(t)}
	if err := c.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { c.Cache.Close() })
	if err := c.Set("k", []byte("v")); err != nil {
		t.Fatal(err)
	}
	if !mr.DB(3).Exists("k") {
		t.Fatal("key not found in DB 3")
	}
	if mr.DB(0).Exists("k") {
		t.Fatal("key leaked into DB 0")
	}
}

func TestBadgerExtendTTLReturnsSetError(t *testing.T) {
	p, _ := badgerFactory(t)
	b := p.(*providers.BadgerCache)
	// A key over the badger size limit makes Set fail.
	if err := b.ExtendTTL(strings.Repeat("k", 70000), []byte("v")); err == nil {
		t.Fatal("ExtendTTL must return the Set error")
	}
}

func TestBadgerGetValueSurvivesLaterWrites(t *testing.T) {
	p, _ := badgerFactory(t)
	b := p.(*providers.BadgerCache)
	want := bytes.Repeat([]byte("a"), 64)
	if err := b.Set("k", want); err != nil {
		t.Fatal(err)
	}
	got, _, err := b.Get("k")
	if err != nil {
		t.Fatal(err)
	}
	// Scribble over whatever backing memory badger handed out.
	for i := range got {
		got[i] = 'z'
	}
	again, _, _ := b.Get("k")
	if !bytes.Equal(again, want) {
		t.Fatalf("returned slice aliases the store: second Get = %q", again)
	}
}

func writeFile(path string) error {
	return os.WriteFile(path, []byte("x"), 0o600)
}

// Close releases the directory lock, so the database can be opened again right away.
func TestBadgerCloseReleasesLock(t *testing.T) {
	dir := t.TempDir()
	first := &providers.BadgerCache{Path: dir, Config: testConfig(t)}
	if err := first.Init(); err != nil {
		t.Fatal(err)
	}
	if err := first.Close(); err != nil {
		t.Fatal(err)
	}

	second := &providers.BadgerCache{Path: dir, Config: testConfig(t)}
	if err := second.Init(); err != nil {
		t.Fatalf("Init after Close: %v", err)
	}
	t.Cleanup(func() { _ = second.Close() })
}

func TestRedisCloseClosesClient(t *testing.T) {
	p, _ := miniredisFactory(t)
	if err := p.Close(); err != nil {
		t.Fatal(err)
	}
	if _, _, err := p.Get("k"); err == nil {
		t.Error("Get after Close should fail")
	}
}

// Init checks that the server answers, so a wrong address is reported at start, not at the first Get.
func TestRedisInitFailsWhenServerIsUnreachable(t *testing.T) {
	c := &providers.RedisCache{Address: "127.0.0.1:1", Config: testConfig(t)}
	if err := c.Init(); err == nil {
		_ = c.Close()
		t.Fatal("Init should fail when the server is unreachable")
	}
}

// A Get on a missing key must not write: it used to delete the key in a write transaction on every miss.
func TestBadgerMissDoesNotWrite(t *testing.T) {
	p, _ := badgerFactory(t)
	c := p.(*providers.BadgerCache)
	before := c.Cache.MaxVersion()
	for range 3 {
		if _, found, err := c.Get(uniqueKey(t, "absent")); err != nil || found {
			t.Fatalf("Get = (found=%v, err=%v), want miss", found, err)
		}
	}
	if after := c.Cache.MaxVersion(); after != before {
		t.Fatalf("MaxVersion %d -> %d: a miss wrote to the database", before, after)
	}
}
