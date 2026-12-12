package lb

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
)

// Hash identifies a Caddy config by its content, not its formatting:
// Caddy hands back what it was loaded with re-encoded, so a rendered config
// and the instance's copy of it hash the same. "null" (no config) hashes
// to "".
func Hash(config []byte) (string, error) {
	var v any
	dec := json.NewDecoder(bytes.NewReader(config))
	// Numbers stay as written, not float64
	dec.UseNumber()
	if err := dec.Decode(&v); err != nil {
		return "", fmt.Errorf("config isn't JSON: %w", err)
	}
	if v == nil {
		return "", nil
	}
	// Map keys come out sorted
	canonical, err := json.Marshal(v)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(canonical)
	return hex.EncodeToString(sum[:]), nil
}
