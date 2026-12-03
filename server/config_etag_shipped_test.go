package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"reflect"
	"sync"
	"testing"
)

// extraKeys lists the object keys present in now but not in orig, at any depth.
func extraKeys(path string, orig, now any) []string {
	var out []string
	switch n := now.(type) {
	case map[string]any:
		o, _ := orig.(map[string]any)
		for k, v := range n {
			ov, ok := o[k]
			if !ok {
				out = append(out, path+"/"+k)
				continue
			}
			out = append(out, extraKeys(path+"/"+k, ov, v)...)
		}
	case []any:
		o, _ := orig.([]any)
		for i, v := range n {
			if i < len(o) {
				out = append(out, extraKeys(fmt.Sprintf("%s/%d", path, i), o[i], v)...)
			}
		}
	}
	return out
}

// The shipped mcp_config.json and a2a_config.json, installed as the system
// layer under an empty user layer (a package install), survive GET → PUT (with
// If-Match) → GET unchanged; the system file is untouched and the user layer
// gains no key.
func TestShippedConnectorsConfigRoundTrip(t *testing.T) {
	for _, c := range []struct{ name, file string }{
		{"mcp", "mcp_config.json"},
		{"a2a", "a2a_config.json"},
	} {
		t.Run(c.name, func(t *testing.T) {
			shipped, err := os.ReadFile(filepath.Join("..", "config", c.file))
			if err != nil {
				t.Fatal(err)
			}
			home, sys := t.TempDir(), t.TempDir()
			t.Setenv("OMNIS_HOME", home)
			t.Setenv("OMNIS_SYSTEM_CONFIG_DIR", sys)
			t.Setenv("OMNIS_CONFIG_DIRS", home+string(os.PathListSeparator)+sys)
			sysFile := filepath.Join(sys, c.file)
			if err := os.WriteFile(sysFile, shipped, 0o644); err != nil {
				t.Fatal(err)
			}
			r := newTestEngine(t, editorFiles())
			first, etag := getParsed(t, r, c.name)
			w := doIfMatch(t, r, http.MethodPut, "/api/config/parsed/"+c.name, map[string]any{"data": first.Data}, etag)
			if w.Code != http.StatusOK {
				t.Fatalf("put: %d %s", w.Code, w.Body.String())
			}
			second, etag2 := getParsed(t, r, c.name)
			if !reflect.DeepEqual(first.Data, second.Data) || etag2 != etag {
				a, _ := json.Marshal(first.Data)
				b, _ := json.Marshal(second.Data)
				t.Fatalf("round trip changed data: %s -> %s (etag %s -> %s)", a, b, etag, etag2)
			}
			if now, _ := os.ReadFile(sysFile); string(now) != string(shipped) {
				t.Fatalf("system file changed:\n%s", now)
			}
			var orig any
			if err := json.Unmarshal(shipped, &orig); err != nil {
				t.Fatal(err)
			}
			if written, err := os.ReadFile(filepath.Join(home, c.file)); err == nil {
				var now any
				if err := json.Unmarshal(written, &now); err != nil {
					t.Fatal(err)
				}
				if extra := extraKeys("", orig, now); len(extra) > 0 {
					t.Fatalf("user %s grew keys: %v\n%s", c.file, extra, written)
				}
			}
		})
	}
}

// Two PUTs carrying the same If-Match at the same time: one wins, the other
// gets 409 (the check and the write are one step per section).
func TestParsedPutIfMatchIsAtomic(t *testing.T) {
	seedConfigFile(t, "mcp_config.json", `{"servers":{"a":{"command":"x"}}}`)
	r := newTestEngine(t, editorFiles())
	_, etag := getParsed(t, r, "mcp")
	const n = 8
	codes := make([]int, n)
	var wg sync.WaitGroup
	start := make(chan struct{})
	for i := 0; i < n; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			<-start
			data := map[string]any{"servers": map[string]any{"a": map[string]any{"command": fmt.Sprintf("c%d", i)}}}
			codes[i] = doIfMatch(t, r, http.MethodPut, "/api/config/parsed/mcp", map[string]any{"data": data}, etag).Code
		}(i)
	}
	close(start)
	wg.Wait()
	ok, conflict := 0, 0
	for _, c := range codes {
		switch c {
		case http.StatusOK:
			ok++
		case http.StatusConflict:
			conflict++
		}
	}
	if ok != 1 || conflict != n-1 {
		t.Fatalf("codes %v: want one 200 and %d 409", codes, n-1)
	}
}
