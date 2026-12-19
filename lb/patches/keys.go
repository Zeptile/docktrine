package patches

import (
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"sync"
)

// trustedKeys are the public keys a published set may be signed with, in
// base64. The private key of each is the PATCHES_SIGNING_KEY secret of the
// patches environment, which only the patches workflow uses
// (docs/releasing.md). To rotate: add the new key here, release, then
// change the secret; drop the old key a release later.
var trustedKeys = []string{
	// 2026-12
	"CYqn9EzfsA3RoA0beTiVyTGJS0PbkNvyiYVnfSjo0zw=",
}

// TrustedKeys are the keys Docktrine checks a set's signature against.
var TrustedKeys = sync.OnceValue(func() []ed25519.PublicKey {
	out := make([]ed25519.PublicKey, len(trustedKeys))
	for i, k := range trustedKeys {
		b, err := base64.StdEncoding.DecodeString(k)
		if err != nil || len(b) != ed25519.PublicKeySize {
			panic("patches: bad trusted key " + k)
		}
		out[i] = b
	}
	return out
})

// KeyFromSeed reads a private key as the secret holds it: the base64 of
// its 32-byte seed.
func KeyFromSeed(s string) (ed25519.PrivateKey, error) {
	b, err := base64.StdEncoding.DecodeString(s)
	if err != nil || len(b) != ed25519.SeedSize {
		return nil, errInvalidSeed
	}
	return ed25519.NewKeyFromSeed(b), nil
}

var errInvalidSeed = errors.New("the key must be the base64 of a 32-byte ed25519 seed")
