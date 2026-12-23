package registry

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Tokens are what Docker sends after logging in, and what Docktrine gives
// nodes to pull with: who, what they may do to which repositories, and
// until when, signed with a key only this server has. They can't be
// revoked on their own, so they don't last long.
const tokenPrefix = "dkr."

const (
	Pull   = "pull"
	Push   = "push"
	Delete = "delete"
)

// Grant is what a token allows on a repository, or on every repository
// when Repo is "*".
type Grant struct {
	Repo    string   `json:"repo"`
	Actions []string `json:"actions"`
}

// Claims are what a token says.
type Claims struct {
	// Who it was issued to, as deploy history names them
	Subject  string `json:"sub"`
	UserID   int64  `json:"uid,omitempty"`
	Username string `json:"user,omitempty"`
	KeyName  string `json:"key,omitempty"`
	// The API key it was issued to: the token stops working with it
	KeyID  int64   `json:"kid,omitempty"`
	Access []Grant `json:"access"`
	// Unix seconds
	Expires int64 `json:"exp"`
}

// Allows reports whether the claims allow an action on a repository.
func (c *Claims) Allows(repo, action string) bool {
	if c == nil {
		return false
	}
	for _, g := range c.Access {
		app, whole := strings.CutSuffix(g.Repo, "/*")
		if g.Repo != repo && g.Repo != "*" && !(whole && app == AppOf(repo)) {
			continue
		}
		for _, a := range g.Actions {
			if a == action || a == "*" {
				return true
			}
		}
	}
	return false
}

// Signer issues and checks tokens.
type Signer struct {
	key []byte
	now func() time.Time
}

// LoadSigner reads the signing key from dir, creating it on first use.
func LoadSigner(dir string) (*Signer, error) {
	path := filepath.Join(dir, "registry-token.key")
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		key := make([]byte, 32)
		if _, err := rand.Read(key); err != nil {
			return nil, err
		}
		data = []byte(hex.EncodeToString(key))
		if err := os.WriteFile(path, data, 0600); err != nil {
			return nil, err
		}
	} else if err != nil {
		return nil, err
	}
	key, err := hex.DecodeString(strings.TrimSpace(string(data)))
	if err != nil || len(key) < 32 {
		return nil, errors.New(path + " is not a valid key; delete it to make a new one")
	}
	return &Signer{key: key, now: time.Now}, nil
}

// Issue makes a token for the claims, valid for ttl.
func (s *Signer) Issue(c Claims, ttl time.Duration) string {
	c.Expires = s.now().Add(ttl).Unix()
	if c.Access == nil {
		c.Access = []Grant{}
	}
	payload, _ := json.Marshal(c)
	body := base64.RawURLEncoding.EncodeToString(payload)
	return tokenPrefix + body + "." + base64.RawURLEncoding.EncodeToString(s.sign(body))
}

// IsToken tells tokens apart from API keys and passwords.
func IsToken(s string) bool {
	return strings.HasPrefix(s, tokenPrefix)
}

var errBadToken = errors.New("the registry token is invalid or expired; log in again")

// Verify returns a token's claims if it is genuine and unexpired.
func (s *Signer) Verify(token string) (*Claims, error) {
	rest, ok := strings.CutPrefix(token, tokenPrefix)
	if !ok {
		return nil, errBadToken
	}
	body, sig, ok := strings.Cut(rest, ".")
	if !ok {
		return nil, errBadToken
	}
	got, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !hmac.Equal(got, s.sign(body)) {
		return nil, errBadToken
	}
	payload, err := base64.RawURLEncoding.DecodeString(body)
	if err != nil {
		return nil, errBadToken
	}
	var c Claims
	if err := json.Unmarshal(payload, &c); err != nil {
		return nil, errBadToken
	}
	if s.now().Unix() >= c.Expires {
		return nil, errBadToken
	}
	return &c, nil
}

func (s *Signer) sign(body string) []byte {
	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte("docktrine registry token\x00"))
	mac.Write([]byte(body))
	return mac.Sum(nil)
}
