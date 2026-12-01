package tui

import "testing"

func TestLineSink(t *testing.T) {
	var s LineSink
	_, _ = s.Write([]byte("dropped\n"))
	var got []string
	s.Set(func(l string) { got = append(got, l) })
	_, _ = s.Write([]byte("Sign in to x: http://u\n"))
	if len(got) != 1 || got[0] != "Sign in to x: http://u" {
		t.Fatalf("got %q", got)
	}
}
