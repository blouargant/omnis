package permissions

import (
	"testing"
	"time"
)

func TestConsentTakeOnce(t *testing.T) {
	c := NewConsents()
	args := map[string]any{"args": []any{"workspaces", "delete", "-n", "ws"}}
	c.Grant("s", "destructive", args)
	names := []string{"destructive", "mcp__iaparc__destructive"}
	if !c.Take("s", names, map[string]any{"args": []any{"workspaces", "delete", "-n", "ws"}}) {
		t.Fatal("first Take should succeed")
	}
	if c.Take("s", names, args) {
		t.Fatal("consent must be one-shot")
	}
}

func TestConsentArgsMustMatch(t *testing.T) {
	c := NewConsents()
	c.Grant("s", "x", map[string]any{"name": "ws-a"})
	if c.Take("s", []string{"x"}, map[string]any{"name": "ws-b"}) {
		t.Fatal("different argument must not match")
	}
	c.Grant("s", "x", map[string]any{"a": 1, "b": 2})
	if !c.Take("s", []string{"x"}, map[string]any{"b": float64(2), "a": float64(1)}) {
		t.Fatal("key order / int vs float64 must not matter")
	}
}

func TestConsentOtherSessionAndTool(t *testing.T) {
	c := NewConsents()
	args := map[string]any{"name": "ws"}
	c.Grant("s", "x", args)
	if c.Take("other", []string{"x"}, args) {
		t.Fatal("other session must not match")
	}
	if c.Take("s", []string{"y"}, args) {
		t.Fatal("other tool must not match")
	}
	if !c.Take("s", []string{"y", "x"}, args) {
		t.Fatal("grant should still be there")
	}
}

func TestConsentExpires(t *testing.T) {
	old := now
	defer func() { now = old }()
	t0 := time.Now()
	now = func() time.Time { return t0 }
	c := NewConsents()
	c.Grant("s", "x", nil)
	now = func() time.Time { return t0.Add(11 * time.Minute) }
	if c.Take("s", []string{"x"}, nil) {
		t.Fatal("expired consent must not match")
	}
}

func TestConsentForget(t *testing.T) {
	c := NewConsents()
	c.Grant("s", "x", nil)
	c.Forget("s")
	if c.Take("s", []string{"x"}, nil) {
		t.Fatal("forgotten consent must not match")
	}
}

func TestConsentNil(t *testing.T) {
	var c *Consents
	c.Grant("s", "x", nil)
	c.Forget("s")
	if c.Take("s", []string{"x"}, nil) {
		t.Fatal("nil store takes nothing")
	}
}
