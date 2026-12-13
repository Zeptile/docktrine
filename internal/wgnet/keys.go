package wgnet

import (
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"fmt"
)

// Keys are WireGuard's: Curve25519, 32 bytes, standard base64 (as `wg
// genkey` and `wg pubkey` print them).

// GenerateKey makes a private key and returns it with its public key. Only
// Docktrine's own member uses it; the gateway and nodes make their own.
func GenerateKey() (private, public string, err error) {
	var k [32]byte
	if _, err := rand.Read(k[:]); err != nil {
		return "", "", err
	}
	// Clamped like `wg genkey`
	k[0] &= 248
	k[31] = (k[31] & 127) | 64
	private = base64.StdEncoding.EncodeToString(k[:])
	public, err = PublicKey(private)
	return private, public, err
}

// PublicKey returns the public key of a private key.
func PublicKey(private string) (string, error) {
	b, err := decodeKey(private)
	if err != nil {
		return "", err
	}
	priv, err := ecdh.X25519().NewPrivateKey(b)
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(priv.PublicKey().Bytes()), nil
}

// CheckKey checks that s is a WireGuard key: 32 bytes in base64.
func CheckKey(s string) error {
	_, err := decodeKey(s)
	return err
}

func decodeKey(s string) ([]byte, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != 32 {
		return nil, fmt.Errorf("not a WireGuard key: want 32 bytes in base64")
	}
	return b, nil
}
