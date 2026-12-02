// Package textfold finds text ignoring case the way Unicode folds it, so
// that "KOSMOS" in Greek capitals, its lowercase spelling with a final
// sigma, and the Kelvin sign all match their plain spellings.
package textfold

import (
	"unicode"
	"unicode/utf8"
)

// fold maps r to one member of its case-folding orbit, the same for every
// member: its smallest.
func fold(r rune) rune {
	if r < utf8.RuneSelf {
		if 'A' <= r && r <= 'Z' {
			return r
		}
		if 'a' <= r && r <= 'z' {
			return r - 'a' + 'A'
		}
		// Other ASCII bytes have no case. The orbits of K and S also hold
		// the Kelvin sign and the long s, whose smallest member is the
		// ASCII capital too.
		return r
	}
	min := r
	for f := unicode.SimpleFold(r); f != r; f = unicode.SimpleFold(f) {
		if f < min {
			min = f
		}
	}
	return min
}

// Query is a needle prepared once for many searches.
type Query struct {
	runes []rune
}

// NewQuery prepares q; an empty q matches nothing.
func NewQuery(q string) Query {
	rs := make([]rune, 0, len(q))
	for _, r := range q {
		rs = append(rs, fold(r))
	}
	return Query{runes: rs}
}

// Empty reports whether the query has nothing to find.
func (q Query) Empty() bool { return len(q.runes) == 0 }

// Len is the query's length in runes.
func (q Query) Len() int { return len(q.runes) }

// Index returns the rune offset in s of the first match of q, or -1.
func (q Query) Index(s string) int {
	n := len(q.runes)
	if n == 0 {
		return -1
	}
	// A window of the last n folded runes of s, as a ring.
	ring := make([]rune, n)
	count := 0
	for _, r := range s {
		ring[count%n] = fold(r)
		count++
		if count < n {
			continue
		}
		start := count - n
		ok := true
		for i := 0; i < n; i++ {
			if ring[(start+i)%n] != q.runes[i] {
				ok = false
				break
			}
		}
		if ok {
			return start
		}
	}
	return -1
}

// Contains reports whether s holds q.
func (q Query) Contains(s string) bool { return q.Index(s) >= 0 }
