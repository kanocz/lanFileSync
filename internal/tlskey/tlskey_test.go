package tlskey

import (
	"bytes"
	"crypto/ed25519"
	"crypto/tls"
	"crypto/x509"
	"net"
	"testing"
	"time"
)

var (
	key1 = bytes.Repeat([]byte{1}, 32)
	key2 = bytes.Repeat([]byte{2}, 32)
)

// echoServer accepts one connection, completes the handshake, echoes one
// byte, and reports the handshake error.
func echoServer(t *testing.T, key []byte) (addr string, hsErr <-chan error) {
	t.Helper()
	sc, err := ServerConfig(key)
	if err != nil {
		t.Fatal(err)
	}
	ln, err := tls.Listen("tcp", "127.0.0.1:0", sc)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	ch := make(chan error, 1)
	go func() {
		c, err := ln.Accept()
		if err != nil {
			ch <- err
			return
		}
		defer c.Close()
		c.SetDeadline(time.Now().Add(5 * time.Second))
		err = c.(*tls.Conn).Handshake()
		ch <- err
		if err == nil {
			b := make([]byte, 1)
			if _, err := c.Read(b); err == nil {
				c.Write(b)
			}
		}
	}()
	return ln.Addr().String(), ch
}

// roundTrip sends one byte and reports whether it came back.
func roundTrip(addr string, cc *tls.Config) bool {
	d := &net.Dialer{Timeout: 5 * time.Second}
	c, err := tls.DialWithDialer(d, "tcp", addr, cc)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(5 * time.Second))
	if _, err := c.Write([]byte{42}); err != nil {
		return false
	}
	b := make([]byte, 1)
	_, err = c.Read(b)
	return err == nil && b[0] == 42
}

func clientConfig(t *testing.T, key []byte) *tls.Config {
	t.Helper()
	cc, err := ClientConfig(key)
	if err != nil {
		t.Fatal(err)
	}
	return cc
}

func TestSameKey(t *testing.T) {
	addr, hs := echoServer(t, key1)
	if !roundTrip(addr, clientConfig(t, key1)) {
		t.Fatal("round trip failed with matching keys")
	}
	if err := <-hs; err != nil {
		t.Fatalf("server handshake: %v", err)
	}
}

func TestWrongKey(t *testing.T) {
	addr, hs := echoServer(t, key1)
	if roundTrip(addr, clientConfig(t, key2)) {
		t.Fatal("client with a different key got data through")
	}
	if err := <-hs; err == nil {
		t.Fatal("server accepted a client with a different key")
	}
}

func TestNoClientCert(t *testing.T) {
	addr, hs := echoServer(t, key1)
	if roundTrip(addr, &tls.Config{InsecureSkipVerify: true}) {
		t.Fatal("client without a certificate got data through")
	}
	if err := <-hs; err == nil {
		t.Fatal("server accepted a client without a certificate")
	}
}

func TestTLS13Only(t *testing.T) {
	addr, hs := echoServer(t, key1)
	cc := clientConfig(t, key1)
	cc.MinVersion = 0
	cc.MaxVersion = tls.VersionTLS12
	if roundTrip(addr, cc) {
		t.Fatal("TLS 1.2 client connected")
	}
	if err := <-hs; err == nil {
		t.Fatal("server completed a TLS 1.2 handshake")
	}
}

func TestDeterministic(t *testing.T) {
	pub := func() ed25519.PublicKey {
		sc, err := ServerConfig(key1)
		if err != nil {
			t.Fatal(err)
		}
		cert, err := x509.ParseCertificate(sc.Certificates[0].Certificate[0])
		if err != nil {
			t.Fatal(err)
		}
		return cert.PublicKey.(ed25519.PublicKey)
	}
	if !pub().Equal(pub()) {
		t.Fatal("same key gave different public keys")
	}
}

// A client that brings a certificate, but not the one derived from the
// shared key, must be turned away by the server.
func TestForeignCertificate(t *testing.T) {
	addr, hs := echoServer(t, key1)
	foreign := clientConfig(t, key2)
	cc := &tls.Config{
		InsecureSkipVerify: true, // this client accepts any server
		Certificates:       foreign.Certificates,
	}
	if roundTrip(addr, cc) {
		t.Fatal("client with a foreign certificate got data through")
	}
	if err := <-hs; err == nil {
		t.Fatal("server accepted a certificate not derived from the shared key")
	}
}
