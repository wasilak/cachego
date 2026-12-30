package cachego_test

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"math/big"
	"net"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/wasilak/cachego"
	"github.com/wasilak/cachego/config"
)

func TestRedisPassword(t *testing.T) {
	mr := miniredis.RunT(t)
	mr.RequireAuth("s3cret")

	if c, err := cachego.New(t.Context(), config.Config{Type: "redis", RedisHost: mr.Addr()}); err == nil {
		_ = c.Close()
		t.Fatal("expected an error without the password")
	}

	c, err := cachego.New(t.Context(), config.Config{Type: "redis", RedisHost: mr.Addr(), RedisPassword: "s3cret"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = c.Close() })
	roundTrip(t, c)
}

// selfSignedServerTLS returns a server TLS config for 127.0.0.1 and a client config that trusts it.
func selfSignedServerTLS(t *testing.T) (server, client *tls.Config) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "cachego-test"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(leaf)
	server = &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}}, MinVersion: tls.VersionTLS12}
	client = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	return server, client
}

func TestRedisTLS(t *testing.T) {
	serverTLS, clientTLS := selfSignedServerTLS(t)
	mr, err := miniredis.RunTLS(serverTLS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(mr.Close)

	if c, err := cachego.New(t.Context(), config.Config{Type: "redis", RedisHost: mr.Addr()}); err == nil {
		_ = c.Close()
		t.Fatal("expected an error: the server speaks TLS and the client does not")
	}

	for name, newCache := range map[string]func() (cachego.CacheInterface, error){
		"New": func() (cachego.CacheInterface, error) {
			return cachego.New(t.Context(), config.Config{Type: "redis", RedisHost: mr.Addr(), RedisTLS: clientTLS})
		},
		"CacheInit": func() (cachego.CacheInterface, error) {
			resetGlobals(t)
			return cachego.CacheInit(t.Context(), config.Config{Type: "redis", RedisHost: mr.Addr(), RedisTLS: clientTLS})
		},
	} {
		t.Run(name, func(t *testing.T) {
			c, err := newCache()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = c.Close() })
			roundTrip(t, c)
		})
	}
}
