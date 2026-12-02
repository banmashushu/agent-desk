package view

// genCache is a bounded per-item cache that never drops what the current
// frames use. It keeps two generations: entries are added to the newer,
// and once that holds limit entries it becomes the older and the older is
// dropped. A hit in the older moves the entry forward. A view reading up to
// limit entries a frame, even past limit in total, keeps finding them
// instead of clearing everything and scanning all of them again.
type genCache[V any] struct {
	limit    int
	cur, old map[string]V
}

func newGenCache[V any](limit int) genCache[V] {
	return genCache[V]{limit: limit}
}

func (g *genCache[V]) get(key string) (V, bool) {
	if v, ok := g.cur[key]; ok {
		return v, true
	}
	v, ok := g.old[key]
	if ok {
		delete(g.old, key)
		g.put(key, v)
	}
	return v, ok
}

func (g *genCache[V]) put(key string, v V) {
	if g.cur == nil {
		g.cur = map[string]V{}
	}
	if _, ok := g.cur[key]; !ok && len(g.cur) >= max(1, g.limit) {
		g.old, g.cur = g.cur, map[string]V{}
	}
	g.cur[key] = v
}

// len is how many entries the cache holds.
func (g *genCache[V]) len() int { return len(g.cur) + len(g.old) }

// prune drops the entries of sessions no longer live; keys start with the
// session ID and a slash.
func (g *genCache[V]) prune(live map[string]bool) {
	pruneBySessionPrefix(g.cur, live)
	pruneBySessionPrefix(g.old, live)
}
