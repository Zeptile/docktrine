package exclusions

import (
	"regexp"
	"strings"
)

var (
	versionPattern = regexp.MustCompile(`^[vV]?\d+(\.\d+){1,2}$|^[vV]\d+$`)
	uuidPattern    = regexp.MustCompile(`^[0-9a-fA-F]{8}-?([0-9a-fA-F]{4}-?){3}[0-9a-fA-F]{12}$`)
	// Someone's address: different for each person, and theirs to keep
	emailPattern = regexp.MustCompile(`.@.+\..`)
	// oauth2, photo1, step-3: a name with a number, not an ID by itself
	namedPattern = regexp.MustCompile(`^[a-zA-Z]+[-_.]?\d+$`)
	// order-123456
	numberedPattern = regexp.MustCompile(`^[a-zA-Z]+[-_]?\d{6,}$`)

	separators = strings.NewReplacer("-", "", "_", "", "=", "")
)

// isID says whether a path's segment looks like an ID by itself: a number, a
// UUID, a long random word, with or without words around it.
func isID(s string) bool {
	if s == "" || versionPattern.MatchString(s) {
		return false
	}
	if uuidPattern.MatchString(s) || emailPattern.MatchString(s) || numberedPattern.MatchString(s) {
		return true
	}
	pieces := strings.FieldsFunc(s, func(r rune) bool { return strings.ContainsRune("-_.~:,=+@", r) })
	numbers := 0
	for _, p := range pieces {
		if isRandom(p) {
			return true
		}
		if digits, letters, _, _ := classes(p); digits > 0 && letters == 0 {
			numbers++
		}
	}
	if numbers > 0 && numbers == len(pieces) {
		return true
	}
	// base64url has - and _ in it, which may leave only short pieces
	joined := separators.Replace(s)
	return len(joined) >= 20 && isMixed(joined)
}

// isRandom says whether a word was made by a machine: hex, base36 or base62.
func isRandom(s string) bool {
	digits, letters, runs, other := classes(s)
	if other || digits == 0 && letters == 0 {
		return false
	}
	if isMixed(s) {
		return true
	}
	if digits == 0 || letters == 0 || namedPattern.MatchString(s) {
		return false
	}
	return len(s) >= 8 && (isHex(s) || runs >= 2) || len(s) >= 20
}

// isMixed says whether s goes back and forth between small letters, capitals
// and digits more than words in camelCase do.
func isMixed(s string) bool {
	if len(s) < 10 {
		return false
	}
	class := func(c byte) int {
		switch {
		case c >= '0' && c <= '9':
			return 0
		case c >= 'a' && c <= 'z':
			return 1
		case c >= 'A' && c <= 'Z':
			return 2
		}
		return 3
	}
	changes, capitals, small := 0, false, false
	for i := range len(s) {
		c := class(s[i])
		if c == 3 {
			return false
		}
		small, capitals = small || c == 1, capitals || c == 2
		if i > 0 && c != class(s[i-1]) {
			changes++
		}
	}
	return small && capitals && changes*10 >= (len(s)-1)*4
}

func isHex(s string) bool {
	return strings.Trim(s, "0123456789abcdef") == "" || strings.Trim(s, "0123456789ABCDEF") == ""
}

// classes counts the digits and letters of s, and how often digits start;
// other says there's something else in it.
func classes(s string) (digits, letters, runs int, other bool) {
	in := false
	for _, c := range s {
		digit := c >= '0' && c <= '9'
		switch {
		case digit:
			digits++
			if !in {
				runs++
			}
		case c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z':
			letters++
		default:
			other = true
		}
		in = digit
	}
	return
}

// maybeID says whether a segment could be a short ID, such as 8f3a. It only
// counts as one when another like it was seen in the same place.
func maybeID(s string) bool {
	digits, letters, _, _ := classes(s)
	return len(s) >= 4 && digits > 0 && letters > 0 &&
		!strings.ContainsAny(s, ".") && !versionPattern.MatchString(s) && !namedPattern.MatchString(s)
}
