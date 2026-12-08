package compress

import (
	"encoding/json"

	"github.com/cespare/xxhash/v2"
	"google.golang.org/genai"
)

// A compaction rewrites only the request being sent: the session history ADK
// keeps is untouched. Without memory of it, every later call starts again from
// the full history, which stays above the trigger, so it is compacted again —
// with a new summary each time (one more model call) and a request whose
// content after the first ~10k tokens differs from the previous one, so the
// provider's prompt cache misses on almost everything. Measured on Verda TB4
// (2026-12-08): 110–145 summaries per long trial, history at 290–304k tokens,
// cache hit 85–89 % (pi: 97–98 %).
//
// checkpoint is that memory. It records which leading contents of the history
// a compaction replaced (by hash) and what it replaced them with; later calls
// whose history still starts with those contents get the same replacement, so
// the request prefix is byte-identical from call to call and only new turns
// follow it. A history that no longer matches (a rewind, an edited turn) drops
// the checkpoint and compaction starts over from the full history, as before.
type checkpoint struct {
	hashes      []uint64         // hashes of the original contents replaced
	replacement []*genai.Content // what the request carries in their place
}

// substitution describes how the current request was built from the
// checkpoint, so the next compaction can extend it.
type substitution struct {
	prefix int      // contents of the request that are the replacement
	hashes []uint64 // hashes of the original contents they stand for
	first  *genai.Content
}

func contentHash(c *genai.Content) uint64 {
	b, err := json.Marshal(c)
	if err != nil {
		return 0
	}
	return xxhash.Sum64(b)
}

func contentHashes(cs []*genai.Content) []uint64 {
	out := make([]uint64, len(cs))
	for i, c := range cs {
		out[i] = contentHash(c)
	}
	return out
}

// cloneContents copies each content and its parts slice, so passes that
// replace a part in place (dedupe, truncate) or callbacks that append one
// (reminders, notes) never change the stored replacement.
func cloneContents(cs []*genai.Content) []*genai.Content {
	out := make([]*genai.Content, len(cs))
	for i, c := range cs {
		if c == nil {
			continue
		}
		cp := *c
		cp.Parts = append([]*genai.Part(nil), c.Parts...)
		out[i] = &cp
	}
	return out
}

// applyCheckpoint replaces the leading contents a previous compaction covered
// by its replacement and returns how the request was built. A history that
// does not start with the recorded contents drops the checkpoint.
func applyCheckpoint(st *sessionState, contents []*genai.Content) ([]*genai.Content, substitution) {
	st.mu.Lock()
	ck := st.ckpt
	st.mu.Unlock()
	if ck == nil {
		return contents, substitution{}
	}
	n := len(ck.hashes)
	ok := len(contents) > n
	for i := 0; ok && i < n; i++ {
		ok = contentHash(contents[i]) == ck.hashes[i]
	}
	if !ok {
		st.mu.Lock()
		if st.ckpt == ck {
			st.ckpt = nil
		}
		st.mu.Unlock()
		return contents, substitution{}
	}
	rep := cloneContents(ck.replacement)
	out := make([]*genai.Content, 0, len(rep)+len(contents)-n)
	out = append(out, rep...)
	out = append(out, contents[n:]...)
	var first *genai.Content
	if len(rep) > 0 {
		first = rep[0]
	}
	return out, substitution{prefix: len(rep), hashes: ck.hashes, first: first}
}

// recordCheckpoint stores the result of a compaction. in is the request the
// pipeline received (with inHashes taken before the passes ran, since they
// replace parts in place), out what it produced, sub how in was built. The
// trailing contents out shares verbatim with in are left to the history; the
// rest of out replaces the originals before them.
func recordCheckpoint(st *sessionState, in []*genai.Content, inHashes []uint64, out []*genai.Content, sub substitution) {
	if sub.prefix > 0 && (len(in) < sub.prefix || in[0] != sub.first) {
		return // not the request applyCheckpoint built
	}
	suffix := 0
	for suffix < len(out) && suffix < len(in)-sub.prefix {
		if contentHash(out[len(out)-1-suffix]) != inHashes[len(in)-1-suffix] {
			break
		}
		suffix++
	}
	// Originals covered: those the previous replacement stood for, plus the
	// contents after it that the passes changed or dropped.
	newEnd := len(in) - suffix
	hashes := make([]uint64, 0, len(sub.hashes)+newEnd-sub.prefix)
	hashes = append(hashes, sub.hashes...)
	hashes = append(hashes, inHashes[sub.prefix:newEnd]...)
	ck := &checkpoint{hashes: hashes, replacement: cloneContents(out[:len(out)-suffix])}
	st.mu.Lock()
	st.ckpt = ck
	st.mu.Unlock()
}
