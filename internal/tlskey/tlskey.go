// Package tlskey turns the shared key into mutual TLS 1.3.
//
// Both sides derive the same ed25519 key pair from the shared key and
// present it in a self-signed certificate. A peer is accepted only when
// its certificate carries that same public key; TLS 1.3 makes each side
// prove it holds the private half. Nothing here is custom cryptography.
package tlskey

import (
	"crypto/ed25519"
	"crypto/hkdf"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"errors"
	"math/big"
	"time"
)

func ServerConfig(key []byte) (*tls.Config, error) {
	c, err := base(key)
	if err != nil {
		return nil, err
	}
	c.ClientAuth = tls.RequireAnyClientCert
	return c, nil
}

func ClientConfig(key []byte) (*tls.Config, error) {
	c, err := base(key)
	if err != nil {
		return nil, err
	}
	// Chain validation is replaced by the public key comparison below.
	c.InsecureSkipVerify = true
	return c, nil
}

func base(key []byte) (*tls.Config, error) {
	seed, err := hkdf.Key(sha256.New, key, nil, "lansync v1 ed25519", ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	priv := ed25519.NewKeyFromSeed(seed)
	pub := priv.Public().(ed25519.PublicKey)

	// Validity dates are never checked: peers compare public keys only.
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "lansync"},
		NotBefore:    time.Unix(0, 0),
		NotAfter:     time.Date(9999, 1, 1, 0, 0, 0, 0, time.UTC),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, pub, priv)
	if err != nil {
		return nil, err
	}

	return &tls.Config{
		MinVersion:   tls.VersionTLS13,
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: priv}},
		// VerifyConnection runs on resumed sessions too; VerifyPeerCertificate does not.
		VerifyConnection: func(cs tls.ConnectionState) error {
			if len(cs.PeerCertificates) == 0 {
				return errors.New("lansync: peer sent no certificate")
			}
			peer, ok := cs.PeerCertificates[0].PublicKey.(ed25519.PublicKey)
			if !ok || !peer.Equal(pub) {
				return errors.New("lansync: peer does not hold the shared key")
			}
			return nil
		},
	}, nil
}
