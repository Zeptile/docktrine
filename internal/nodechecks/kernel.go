package nodechecks

import (
	"cmp"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var (
	digits   = regexp.MustCompile(`\d+`)
	notWords = regexp.MustCompile(`[^a-z]+`)
)

// kernelFlavour is what tells kernels apart that don't replace each other,
// such as generic and lowlatency, or arch and lts.
func kernelFlavour(version string) string {
	return strings.Trim(notWords.ReplaceAllString(strings.ToLower(version), "-"), "-")
}

func compareKernels(a, b string) int {
	x, y := digits.FindAllString(a, -1), digits.FindAllString(b, -1)
	for i := range min(len(x), len(y)) {
		m, _ := strconv.Atoi(x[i])
		n, _ := strconv.Atoi(y[i])
		if m != n {
			return cmp.Compare(m, n)
		}
	}
	return cmp.Compare(len(x), len(y))
}

// newerKernel is the newest installed kernel that would replace the running
// one, or "". known is false when the list says nothing about it.
func newerKernel(running string, installed []string) (newer string, known bool) {
	newest := ""
	for _, k := range installed {
		if kernelFlavour(k) == kernelFlavour(running) && (newest == "" || compareKernels(k, newest) > 0) {
			newest = k
		}
		known = known || k == running
	}
	// Some distributions remove the old one's files at once: then what's
	// there is what the next start runs
	if newest != "" && (compareKernels(newest, running) > 0 || !known) {
		return newest, true
	}
	return "", known
}

// oldKernel is when a kernel is so old that updates probably aren't
// installed: distributions have one every few weeks.
const oldKernel = 180 * 24 * time.Hour

var (
	isoDate  = regexp.MustCompile(`\b(20\d\d-\d\d-\d\d)\b`)
	wordDate = regexp.MustCompile(`\b(\d{1,2}) (Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) (20\d\d)\b`)
	// NixOS's, in seconds. Shorter ones are the 1980 of a build without a date
	epochDate = regexp.MustCompile(`@([1-9]\d{9})\b`)
	unixDate  = regexp.MustCompile(`\b(Jan|Feb|Mar|Apr|May|Jun|Jul|Aug|Sep|Oct|Nov|Dec) +(\d{1,2}) \d\d:\d\d:\d\d (?:[A-Z]+ )?(20\d\d)\b`)
)

// kernelBuilt is the day in what `uname -v` says.
func kernelBuilt(version string) (time.Time, bool) {
	if m := epochDate.FindStringSubmatch(version); m != nil {
		at, err := strconv.ParseInt(m[1], 10, 64)
		return time.Unix(at, 0).UTC(), err == nil
	}
	layout, day := "", ""
	if m := isoDate.FindString(version); m != "" {
		layout, day = time.DateOnly, m
	} else if m := wordDate.FindString(version); m != "" {
		layout, day = "2 Jan 2006", m
	} else if m := unixDate.FindStringSubmatch(version); m != nil {
		layout, day = "2 Jan 2006", m[2]+" "+m[1]+" "+m[3]
	}
	t, err := time.Parse(layout, day)
	return t, day != "" && err == nil
}
