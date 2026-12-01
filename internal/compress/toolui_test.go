package compress

import (
	"strings"
	"testing"

	"github.com/blouargant/omnis/core/toolmedia"
)

func TestRenderResponseDropsUIKey(t *testing.T) {
	r := map[string]any{
		"output":        map[string]any{"rows": 3},
		toolmedia.UIKey: map[string]any{"resource_uri": "ui://s/v"},
	}
	got := renderResponse(r)
	if strings.Contains(got, "resource_uri") || !strings.Contains(got, "rows") {
		t.Fatalf("rendered %q", got)
	}
	if _, ok := r[toolmedia.UIKey]; !ok {
		t.Fatal("caller's map modified")
	}
}
