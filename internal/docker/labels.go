package docker

import (
	"slices"
	"sort"
	"strings"
)

// reservedPrefixes are the labels the node's ingress and Docktrine act on.
var reservedPrefixes = []string{"traefik.", "docktrine."}

// ReservedLabels lists the labels an image sets that only Docktrine may,
// less those the container sets itself (own), which win over the image's.
func ReservedLabels(image, own map[string]string) []string {
	bad := []string{}
	for k := range image {
		if _, ok := own[k]; ok {
			continue
		}
		if IsReservedLabel(k) {
			bad = append(bad, k)
		}
	}
	sort.Strings(bad)
	return bad
}

// IsReservedLabel reports whether only Docktrine may set the label.
func IsReservedLabel(key string) bool {
	return slices.ContainsFunc(reservedPrefixes, func(p string) bool {
		return strings.HasPrefix(strings.ToLower(key), p)
	})
}
