package textfold

import "testing"

func TestIndex(t *testing.T) {
	cases := []struct {
		s, q string
		want int
	}{
		{"ΤΟ ΣΥΣΤΗΜΑ ΟΝΟΜΑΖΕΤΑΙ ΚΟΣΜΟΣ", "κοσμος", 22},
		{"ΤΟ ΣΥΣΤΗΜΑ ΟΝΟΜΑΖΕΤΑΙ ΚΟΣΜΟΣ", "ΚΟΣΜΟΣ", 22},
		{"KK needle", "NEEDLE", 3},
		{"Kelvin", "kelvin", 0},
		{"中文特殊内容🌏", "特殊内容🌏", 2},
		{"x\r\nNEEDLE", "needle", 3},
		{"abc", "abcd", -1},
		{"abc", "", -1},
		{"aaab", "aab", 1},
	}
	for _, c := range cases {
		if got := NewQuery(c.q).Index(c.s); got != c.want {
			t.Errorf("Index(%q, %q) = %d, want %d", c.s, c.q, got, c.want)
		}
	}
}
