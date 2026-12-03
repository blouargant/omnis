package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"sync"
)

// sectionETag is a strong validator for a parsed config section: the first 32
// hex chars of sha256 over its JSON (encoding/json sorts map keys, so the
// result is deterministic).
func sectionETag(data any) string {
	b, _ := json.Marshal(data)
	sum := sha256.Sum256(b)
	return `"` + hex.EncodeToString(sum[:])[:32] + `"`
}

// ifMatchMatches compares an If-Match header with the current ETag, ignoring a
// weak prefix and surrounding quotes on both sides. An empty header means "no
// check requested".
func ifMatchMatches(header, etag string) bool {
	if strings.TrimSpace(header) == "" {
		return true
	}
	norm := func(s string) string {
		s = strings.TrimSpace(s)
		s = strings.TrimPrefix(s, "W/")
		return strings.Trim(s, `"`)
	}
	return norm(header) == norm(etag)
}

// sectionLocks serialises the PUTs of one parsed section, so the If-Match
// check and the write are one step: two PUTs carrying the same ETag cannot
// both pass the check before either has written.
var sectionLocks sync.Map // section name -> *sync.Mutex

func sectionLock(name string) *sync.Mutex {
	mu, _ := sectionLocks.LoadOrStore(name, &sync.Mutex{})
	return mu.(*sync.Mutex)
}
