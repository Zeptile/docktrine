package docktrine

import (
	"hash/fnv"
	"math/bits"
	"sync"
	"time"
)

// theLimits has every route's counters. It belongs to the process, not to
// a config: a load neither resets nor copies it, and what a removed limit
// counted ages out.
var theLimits = newLimitStore(maxCounters)

const (
	// maxCounters bounds the memory: one per visitor and limit, 18 MiB
	// when full. Past it, the ones used longest ago go first.
	maxCounters = 1 << 17
	limitShards = 16
	// A visitor over a limit makes an event at most this often, so a flood
	// neither fills the ring nor Docktrine's database...
	limitEventEvery = 10 * time.Second
	// ...and all of them together this many a second, after a burst
	limitEventRate  = 10
	limitEventBurst = 100
)

type limitKey struct{ limit, visitor uint64 }

// limitID identifies a limit across configs, from what it counts.
func limitID(parts ...string) uint64 {
	h := fnv.New64a()
	for _, p := range parts {
		h.Write([]byte(p))
		h.Write([]byte{0})
	}
	return h.Sum64()
}

type limitStore struct {
	// Monotonic, so a clock change neither frees nor locks anyone
	now    func() time.Duration
	shards [limitShards]limitShard

	mu sync.Mutex
	// Events that may be logged now, as of at
	tokens float64
	at     time.Duration
}

// limitShard is a part of the counters with its own lock: a map into a
// slice of them, linked from the newest used to the
// oldest.
type limitShard struct {
	mu             sync.Mutex
	index          map[limitKey]int32
	entries        []counter
	newest, oldest int32
	size           int
}

// counter is a sliding window made of two fixed ones: what the previous
// one counted weighs less as this one goes on.
type counter struct {
	key       limitKey
	start     time.Duration
	per       time.Duration
	cur, prev uint32
	// Over the limit: the last event, its request ID, and the requests
	// over it since
	logged       time.Duration
	id           uint64
	skipped      uint32
	newer, older int32
}

const none = int32(-1)

func newLimitStore(size int) *limitStore {
	began := time.Now()
	s := &limitStore{now: func() time.Duration { return time.Since(began) }, tokens: limitEventBurst}
	for i := range s.shards {
		s.shards[i] = limitShard{index: map[limitKey]int32{}, newest: none, oldest: none, size: max(1, size/limitShards)}
	}
	return s
}

// taken is what a limit says of one request.
type taken struct {
	ok bool
	// Refused: how long until one would pass
	wait time.Duration
	// Refused: whether to log it; its ID, or that of the visitor's last
	// logged one; and how many weren't logged in between
	log     bool
	id      uint64
	skipped uint32
}

// take counts a request, unless it's over the limit: refused ones don't
// count, so a visitor who slows down gets through again.
func (s *limitStore) take(k limitKey, limit int, per time.Duration) taken {
	sh := s.shard(k)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	now := s.now()
	c := sh.counter(k, now, per)
	before := c.slide(now, per)
	gone := now - c.start
	if before+int(c.cur) < limit {
		c.cur++
		return taken{ok: true}
	}

	t := taken{}
	if left := limit - int(c.cur); left > 0 {
		// Once the previous window weighs less than what's left
		t.wait = fraction(per, left, int(c.prev)) - gone
	} else {
		// In the next window, once this one does
		t.wait = per - gone + fraction(per, limit, int(c.cur))
	}
	t.wait = max(t.wait, 1)
	if (c.id == 0 || now-c.logged >= limitEventEvery) && s.mayLog(now) {
		t.log, t.skipped = true, c.skipped
		c.logged, c.id, c.skipped = now, newID(), 0
	} else {
		c.skipped++
		if c.id == 0 {
			t.id = newID()
			return t
		}
	}
	t.id = c.id
	return t
}

// slide moves the windows on to now, and says what the previous one still
// weighs.
func (c *counter) slide(now, per time.Duration) int {
	switch gone := now - c.start; {
	case gone >= 2*per:
		c.start, c.prev, c.cur = now, 0, 0
	case gone >= per:
		c.start, c.prev, c.cur = c.start+per, c.cur, 0
	}
	return int(mulDiv(uint64(c.prev), uint64(per-(now-c.start)), uint64(per)))
}

// count counts a request for k, up to most.
func (s *limitStore) count(k limitKey, most int, per time.Duration) {
	sh := s.shard(k)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	now := s.now()
	c := sh.counter(k, now, per)
	if c.slide(now, per)+int(c.cur) < most {
		c.cur++
	}
}

// seen is k's count, without starting one that isn't there.
func (s *limitStore) seen(k limitKey) int {
	sh := s.shard(k)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	i, ok := sh.index[k]
	if !ok {
		return 0
	}
	c := &sh.entries[i]
	return c.slide(s.now(), c.per) + int(c.cur)
}

// reset starts a counter again.
func (s *limitStore) reset(k limitKey) {
	sh := s.shard(k)
	sh.mu.Lock()
	defer sh.mu.Unlock()
	if i, ok := sh.index[k]; ok {
		sh.entries[i].cur, sh.entries[i].prev = 0, 0
	}
}

func (s *limitStore) shard(k limitKey) *limitShard {
	return &s.shards[(k.limit^k.visitor^k.visitor>>32)*0x9e3779b97f4a7c15>>60]
}

// fraction is how far into a window the one before it, which counted n,
// weighs less than left.
func fraction(per time.Duration, left, n int) time.Duration {
	if left > n {
		return 0
	}
	// n * (per - x) < left * per; at most a nanosecond more than needed
	return per - time.Duration(mulDiv(uint64(left), uint64(per), uint64(n))) + 1
}

// mulDiv is a * b / c, rounded down: a day in nanoseconds times a million
// requests is over 64 bits. The result must fit.
func mulDiv(a, b, c uint64) uint64 {
	hi, lo := bits.Mul64(a, b)
	q, _ := bits.Div64(hi, lo, c)
	return q
}

// mayLog takes one of the events all limits share.
func (s *limitStore) mayLog(now time.Duration) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tokens = min(limitEventBurst, s.tokens+max(0, now-s.at).Seconds()*limitEventRate)
	s.at = max(s.at, now)
	if s.tokens < 1 {
		return false
	}
	s.tokens--
	return true
}

// counter finds k's counter, or starts one: in a new entry while there's
// room, unless the oldest counts nothing any more, else in the oldest's.
func (sh *limitShard) counter(k limitKey, now, per time.Duration) *counter {
	i, ok := sh.index[k]
	if ok {
		sh.unlink(i)
	} else {
		if o := sh.oldest; o != none && (len(sh.entries) >= sh.size || now-sh.entries[o].start >= 2*sh.entries[o].per) {
			i = o
			sh.unlink(i)
			delete(sh.index, sh.entries[i].key)
		} else {
			i = int32(len(sh.entries))
			sh.entries = append(sh.entries, counter{})
		}
		sh.entries[i] = counter{key: k, start: now, per: per}
		sh.index[k] = i
	}
	c := &sh.entries[i]
	c.newer, c.older = none, sh.newest
	if sh.newest != none {
		sh.entries[sh.newest].newer = i
	}
	sh.newest = i
	if sh.oldest == none {
		sh.oldest = i
	}
	return c
}

func (sh *limitShard) unlink(i int32) {
	c := &sh.entries[i]
	if c.newer != none {
		sh.entries[c.newer].older = c.older
	} else {
		sh.newest = c.older
	}
	if c.older != none {
		sh.entries[c.older].newer = c.newer
	} else {
		sh.oldest = c.newer
	}
}

// len is how many counters there are.
func (s *limitStore) len() int {
	n := 0
	for i := range s.shards {
		s.shards[i].mu.Lock()
		n += len(s.shards[i].index)
		s.shards[i].mu.Unlock()
	}
	return n
}
