package view

// Typed keys keep rows of different lists from ever comparing equal, as two
// plain strings could: an item whose ID happens to be a session's ID, or a
// word the interface uses itself, stays a different key.
type (
	sessionKey string
	itemKey    string
)
