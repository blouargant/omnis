// Package collicons is the Lucide icon catalogue a collection's icon is chosen
// from: the vendored tags file (name → keywords), embedded so the server can
// check a name and rank icons by keyword without reading the web directory.
// Regenerate tags.json with `make vendor-lucide`.
package collicons

import (
	_ "embed"
	"encoding/json"
	"log"
	"sort"
	"strings"
	"sync"
)

//go:embed tags.json
var tagsJSON []byte

var (
	loadOnce sync.Once
	tags     map[string][]string
	names    []string
)

func load() {
	loadOnce.Do(func() {
		if err := json.Unmarshal(tagsJSON, &tags); err != nil {
			log.Printf("collicons: cannot parse the embedded catalogue: %v", err)
			tags = map[string][]string{}
		}
		names = make([]string, 0, len(tags))
		for n := range tags {
			names = append(names, n)
		}
		sort.Strings(names)
	})
}

// Count is the number of icons in the catalogue.
func Count() int { load(); return len(names) }

// Valid reports whether name is an icon of the catalogue.
func Valid(name string) bool {
	load()
	_, ok := tags[name]
	return ok
}

// Rank orders the catalogue against keywords (most fitting first) and returns
// at most n icon names. Per keyword, an exact name scores highest, then an
// exact tag, then a part of a hyphenated name, then a name containing the keyword
// (3+ characters); earlier keywords weigh more. Icons with no match are left out.
func Rank(keywords []string, n int) []string {
	load()
	if n <= 0 {
		return []string{}
	}
	var kws []string
	for _, k := range keywords {
		if k = strings.ToLower(strings.TrimSpace(k)); k != "" && !contains(kws, k) {
			kws = append(kws, k)
		}
	}
	score := map[string]int{}
	for i, k := range kws {
		w := len(kws) - i
		for _, name := range names {
			s := 0
			switch {
			case name == k:
				s = 100 * w
			case contains(tags[name], k):
				s = 10 * w
			case contains(strings.Split(name, "-"), k):
				s = 5 * w
			case len(k) >= 3 && strings.Contains(name, k):
				s = 3 * w
			}
			if s > 0 {
				score[name] += s
			}
		}
	}
	out := make([]string, 0, len(score))
	for name := range score {
		out = append(out, name)
	}
	sort.Slice(out, func(a, b int) bool {
		if score[out[a]] != score[out[b]] {
			return score[out[a]] > score[out[b]]
		}
		return out[a] < out[b]
	})
	if len(out) > n {
		out = out[:n]
	}
	return out
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}
