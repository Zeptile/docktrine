package version

import (
	"fmt"
	"strconv"
	"strings"
)

// Compare orders two release versions of the form MAJOR.MINOR.PATCH, with
// an optional leading "v". It returns -1, 0 or 1, and an error for
// anything else (dev builds, "git describe" strings, pre-releases), which
// are not comparable.
func Compare(a, b string) (int, error) {
	pa, err := parse(a)
	if err != nil {
		return 0, err
	}
	pb, err := parse(b)
	if err != nil {
		return 0, err
	}
	for i := range pa {
		if pa[i] != pb[i] {
			if pa[i] < pb[i] {
				return -1, nil
			}
			return 1, nil
		}
	}
	return 0, nil
}

func parse(s string) ([3]int, error) {
	var out [3]int
	parts := strings.Split(strings.TrimPrefix(s, "v"), ".")
	if len(parts) != 3 {
		return out, fmt.Errorf("%q is not a MAJOR.MINOR.PATCH version", s)
	}
	for i, p := range parts {
		n, err := strconv.Atoi(p)
		if err != nil || n < 0 || p != strconv.Itoa(n) {
			return out, fmt.Errorf("%q is not a MAJOR.MINOR.PATCH version", s)
		}
		out[i] = n
	}
	return out, nil
}
