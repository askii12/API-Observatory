// Package auth authenticates API requests with API keys (ADR-0006).
package auth

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

const (
	keyPrefix = "obs_"
	// displayPrefixLength is how many characters after keyPrefix are kept
	// to identify a key.
	displayPrefixLength = 8
)

// NewKey returns a new random key, the prefix shown to identify it and the
// hash stored in its place.
func NewKey() (key, prefix, hash string) {
	key = keyPrefix + rand.Text() // 26 base32 characters, 130 bits
	return key, key[len(keyPrefix) : len(keyPrefix)+displayPrefixLength], Hash(key)
}

// Hash returns the stored form of a key: hex SHA-256. A fast hash is enough
// for a random 130-bit key: there is nothing to brute-force.
func Hash(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

// LooksLikeKey rejects values that cannot be a key before any database
// lookup.
func LooksLikeKey(value string) bool {
	return strings.HasPrefix(value, keyPrefix) && len(value) == len(keyPrefix)+26
}
