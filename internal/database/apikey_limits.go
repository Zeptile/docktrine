package database

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Limits on API keys: until when they work and from where (design:
// docs/roadmap/security.md#keys). Requests are checked against them in one
// place, middleware.CheckKey.

const (
	// DefaultKeyExpiryDays is how long new keys last unless changed.
	DefaultKeyExpiryDays = 90
	// KeyWarnBefore is how long before a key expires its owner is warned.
	KeyWarnBefore = 7 * 24 * time.Hour

	maxKeyExpiryDays    = 3650
	maxAllowedAddresses = 50

	metaKeyExpiryDays = "key_expiry_days"
)

// KeyLimits are what a key is made with, or changed to.
type KeyLimits struct {
	// Days from now; 0: it doesn't expire. nil: the default for a new key,
	// no change for an existing one
	ExpiresInDays *int
	// Empty: from anywhere. nil: the same for a new key, no change for an
	// existing one
	AllowedAddresses *[]string
	// Sensitive actions don't wait for the owner's approval. nil: they do for
	// a new key that has an owner, no change for an existing one
	Unattended *bool
}

// Expired reports whether the key stopped working by now.
func (k *APIKey) Expired(now time.Time) bool {
	return k.ExpiresAt != nil && !k.ExpiresAt.After(now)
}

// AllowedFrom reports whether the key works from an address. One that
// can't be read is only fine for a key that works from anywhere.
func (k *APIKey) AllowedFrom(address string) bool {
	if len(k.AllowedAddresses) == 0 {
		return true
	}
	ip, err := netip.ParseAddr(address)
	if err != nil {
		return false
	}
	ip = ip.Unmap().WithZone("")
	for _, a := range k.AllowedAddresses {
		if p, err := parseAllowed(a); err == nil && p.Contains(ip) {
			return true
		}
	}
	return false
}

func parseAllowed(s string) (netip.Prefix, error) {
	s = strings.TrimSpace(s)
	if !strings.Contains(s, "/") {
		ip, err := netip.ParseAddr(s)
		if err != nil || ip.Zone() != "" {
			return netip.Prefix{}, fmt.Errorf("%q isn't an IP address or a network such as 203.0.113.0/24", s)
		}
		ip = ip.Unmap()
		return netip.PrefixFrom(ip, ip.BitLen()), nil
	}
	p, err := netip.ParsePrefix(s)
	if err != nil {
		return p, fmt.Errorf("%q isn't an IP address or a network such as 203.0.113.0/24", s)
	}
	if p.Addr().Is4In6() {
		return p, fmt.Errorf("%q: write it as an IPv4 network", s)
	}
	return p.Masked(), nil
}

// ParseAllowedAddresses checks a list of addresses and networks, and
// returns it in its usual form, without repeats.
func ParseAllowedAddresses(list []string) ([]string, error) {
	out := []string{}
	for _, s := range list {
		p, err := parseAllowed(s)
		if err != nil {
			return nil, err
		}
		text := p.String()
		if p.IsSingleIP() {
			text = p.Addr().String()
		}
		if !slices.Contains(out, text) {
			out = append(out, text)
		}
	}
	if len(out) > maxAllowedAddresses {
		return nil, fmt.Errorf("%d addresses: %d at most; use networks", len(out), maxAllowedAddresses)
	}
	return out, nil
}

// allowsMore reports whether a key limited to after works from somewhere
// it didn't when limited to before.
func allowsMore(before, after []string) bool {
	if len(before) == 0 {
		return false
	}
	if len(after) == 0 {
		return true
	}
	return slices.ContainsFunc(after, func(a string) bool {
		n, err := parseAllowed(a)
		return err != nil || !slices.ContainsFunc(before, func(b string) bool {
			o, err := parseAllowed(b)
			return err == nil && o.Bits() <= n.Bits() && o.Contains(n.Addr())
		})
	})
}

func checkKeyExpiryDays(days int) error {
	if days < 0 || days > maxKeyExpiryDays {
		return fmt.Errorf("key expiry %d: 0 (never) to %d days", days, maxKeyExpiryDays)
	}
	return nil
}

// keyExpiry is when a key made or renewed now for days expires; nil: never.
func keyExpiry(days int, now time.Time) (*time.Time, error) {
	if err := checkKeyExpiryDays(days); err != nil || days == 0 {
		return nil, err
	}
	t := now.UTC().Add(time.Duration(days) * 24 * time.Hour)
	return &t, nil
}

func keyExpiryDays(q interface {
	QueryRow(string, ...any) *sql.Row
}) (int, error) {
	var v string
	err := q.QueryRow(`SELECT value FROM docktrine_meta WHERE key = ?`, metaKeyExpiryDays).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultKeyExpiryDays, nil
	}
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(v)
}

// KeyExpiryDays is how long new keys last by default; 0: they don't expire.
func (db *DB) KeyExpiryDays() (int, error) { return keyExpiryDays(db) }

// SetKeyExpiryDays changes the default for keys made from now on.
func (db *DB) SetKeyExpiryDays(days int) error {
	if err := checkKeyExpiryDays(days); err != nil {
		return err
	}
	_, err := db.Exec(`INSERT INTO docktrine_meta (key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, metaKeyExpiryDays, strconv.Itoa(days))
	return err
}

// KeyChange is what changes about a key; what's nil stays.
type KeyChange struct {
	Name *string
	// The username of who it belongs to from now on: only for a key without
	// an owner
	Owner *string
	KeyLimits
}

// UpdateAPIKey changes a key and returns it; nil if no key has this ID. A
// key that works for longer, from more addresses or without approval is
// announced like a new one. Getting an owner isn't: the key could do everything, and
// can do what they can from now on.
func (db *DB) UpdateAPIKey(id int64, change KeyChange, by string) (*APIKey, error) {
	name, limits := change.Name, change.KeyLimits
	tx, err := db.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	k, err := scanAPIKey(tx.QueryRow(apiKeySelect+` WHERE k.id = ?`, id))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	loosened := []string{}
	if name != nil {
		if k.Name = strings.TrimSpace(*name); k.Name == "" {
			return nil, fmt.Errorf("name is required")
		}
	}
	if change.Owner != nil {
		// Moving a key from one person to another would hand whoever holds
		// it the other's access
		if k.UserID != nil {
			return nil, ErrAPIKeyHasOwner
		}
		owner, err := keyOwner(tx, *change.Owner)
		if err != nil {
			return nil, err
		}
		k.UserID, k.Owner = &owner.ID, owner.Username
	}
	if limits.ExpiresInDays != nil {
		expires, err := keyExpiry(*limits.ExpiresInDays, time.Now())
		if err != nil {
			return nil, err
		}
		if k.ExpiresAt != nil && expires == nil {
			loosened = append(loosened, "doesn't expire any more")
		} else if k.ExpiresAt != nil && expires.After(*k.ExpiresAt) {
			loosened = append(loosened, "was renewed until "+expires.Format("2006-01-02"))
		}
		k.ExpiresAt = expires
	}
	if limits.AllowedAddresses != nil {
		allowed, err := ParseAllowedAddresses(*limits.AllowedAddresses)
		if err != nil {
			return nil, err
		}
		if allowsMore(k.AllowedAddresses, allowed) {
			from := "any address"
			if len(allowed) > 0 {
				from = strings.Join(allowed, ", ")
			}
			loosened = append(loosened, "now works from "+from)
		}
		k.AllowedAddresses = allowed
	}
	if limits.Unattended != nil {
		if !*limits.Unattended && k.UserID == nil {
			return nil, fmt.Errorf("this API key has no owner who could approve what it does: give it one first")
		}
		if *limits.Unattended && !k.Unattended {
			loosened = append(loosened, "no longer waits for approval of sensitive actions")
		}
		k.Unattended = *limits.Unattended
	}
	allowed, err := json.Marshal(k.AllowedAddresses)
	if err != nil {
		return nil, err
	}
	_, err = tx.Exec(`UPDATE api_keys SET name = ?, user_id = ?, expires_at = ?, allowed_addresses = ?, unattended = ? WHERE id = ?`,
		k.Name, k.UserID, k.ExpiresAt, string(allowed), k.Unattended, id)
	if isUniqueViolation(err, "api_keys.name") {
		return nil, ErrAPIKeyNameTaken
	}
	if err != nil {
		return nil, err
	}
	if len(loosened) > 0 {
		if err := announceLoosened(tx, k, loosened, by); err != nil {
			return nil, err
		}
	}
	return k, tx.Commit()
}

// expiresNote ends a message about a new key.
func expiresNote(t *time.Time) string {
	if t == nil {
		return ""
	}
	return "; it expires on " + t.UTC().Format("2006-01-02")
}
