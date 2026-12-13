package permissions

import "testing"

func TestConnectorDefaultAllows(t *testing.T) {
	b := func(v bool) *bool { return &v }
	none := (*ToolAnnotations)(nil)
	ro := &ToolAnnotations{ReadOnlyHint: true}
	des := &ToolAnnotations{DestructiveHint: b(true)}
	cases := []struct {
		perm string
		ann  *ToolAnnotations
		want bool
	}{
		{"", none, true}, {"", ro, true}, {"", des, false},
		{"allow", none, true}, {"allow", ro, true}, {"allow", des, true},
		{"read_only", none, false}, {"read_only", ro, true}, {"read_only", des, false},
		{"ask", none, false}, {"ask", ro, false}, {"ask", des, false},
		{"bogus", none, false}, {"bogus", ro, false},
	}
	for _, c := range cases {
		if got := ConnectorDefaultAllows(c.perm, c.ann); got != c.want {
			t.Errorf("%q %+v = %v, want %v", c.perm, c.ann, got, c.want)
		}
	}
}
