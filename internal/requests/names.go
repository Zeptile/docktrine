package requests

import (
	"regexp"
	"strings"
	"unicode"
)

// What a secret is replaced by. No rule matches it, and cleaning it again
// leaves it as it is.
const (
	placeholder = "redacted"
	// In a path: exclusions.Fold must see that something else goes there
	pathPlaceholder = "00000000-0000-0000-0000-000000000000"
)

// Names of secrets, wherever they are in a name written without separators or
// capitals: newPassword, csrfmiddlewaretoken, X-Api-Key.
var secretParts = []string{
	"password", "passwd", "passphrase", "passcode", "pwd", "secret", "token", "credential",
	"apikey", "accesskey", "privatekey", "authkey", "encryptionkey", "signingkey", "csrf", "xsrf",
	"authorization", "authenticat", "assertion", "samlresponse", "samlrequest", "verifier",
	"sessionid", "sessid", "sessionkey", "cardnumber", "securitycode", "recoverycode", "backupcode",
}

// Names of secrets when they're a word of their own: pin, but not shipping.
var secretWords = map[string]bool{
	"pass": true, "pin": true, "otp": true, "totp": true, "mfa": true, "jwt": true, "bearer": true, "sid": true,
	"cvv": true, "cvc": true, "ssn": true, "mnemonic": true, "passkey": true,
}

// Names that are as often of something else, such as a code editor's code or a
// list's keys: a secret only when the value was made by a machine.
var vagueWords = map[string]bool{
	"key": true, "code": true, "auth": true, "session": true, "signature": true, "sig": true, "hash": true,
	"state": true, "nonce": true, "ticket": true, "challenge": true, "invite": true, "invitation": true,
	"reset": true, "verify": true, "verification": true, "confirm": true, "confirmation": true, "activate": true,
	"activation": true, "unsubscribe": true, "magic": true, "share": true,
}

// Headers with one of these words are secret whatever their value.
var headerWords = map[string]bool{"key": true, "auth": true, "session": true, "signature": true, "identity": true, "dpop": true}

func words(name string) []string {
	var out []string
	var b strings.Builder
	flush := func() {
		if b.Len() > 0 {
			out = append(out, strings.ToLower(b.String()))
			b.Reset()
		}
	}
	small := false
	for _, r := range name {
		if !unicode.IsLetter(r) && !unicode.IsDigit(r) {
			flush()
			small = false
			continue
		}
		if unicode.IsUpper(r) && small {
			flush()
		}
		small = !unicode.IsUpper(r)
		b.WriteRune(r)
	}
	flush()
	return out
}

// isSecret says whether a name is a secret's.
func isSecret(name string) bool {
	ws := words(name)
	joined := strings.Join(ws, "")
	for _, p := range secretParts {
		if strings.Contains(joined, p) {
			return true
		}
	}
	return hasWord(ws, secretWords)
}

func hasWord(ws []string, in map[string]bool) bool {
	for _, w := range ws {
		// address1, key2
		if in[strings.TrimRight(w, "0123456789")] {
			return true
		}
	}
	return false
}

// secretValue says whether what's under a name is a secret.
func secretValue(name, value string) bool {
	return isSecret(name) || madeByMachine(value) && hasWord(words(name), vagueWords)
}

var machinePattern = regexp.MustCompile(`^[A-Za-z0-9_.~+/=:%-]{16,}$`)

func madeByMachine(s string) bool {
	return machinePattern.MatchString(s) && strings.ContainsAny(s, "0123456789") &&
		strings.ContainsFunc(s, func(r rune) bool { return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' })
}

func isSecretHeader(low string) bool {
	// The browser's own say nothing about who it is
	if strings.HasPrefix(low, "sec-") || strings.HasPrefix(low, "access-control-") {
		return false
	}
	return isSecret(low) || hasWord(words(low), headerWords)
}
