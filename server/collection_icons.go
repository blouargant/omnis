package main

import (
	"context"
	"errors"
	"net/http"
	"sort"
	"strings"

	"github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/collicons"
	"github.com/blouargant/omnis/internal/sessions"
	"github.com/gin-gonic/gin"
)

const (
	iconSuggestionsMax = 8
	iconSearchMax      = 24
	iconTitlesMax      = 20
)

// iconKeywords asks the model for English keywords describing a collection or a
// search. A package variable so tests can replace the model.
var iconKeywords = func(d serverDeps, ctx context.Context, in agent.IconInput) ([]string, error) {
	if d.Manager == nil {
		return nil, errors.New("no agent manager")
	}
	return d.Manager.SuggestIconKeywords(ctx, in)
}

// knownIcon returns icon when the vendored catalogue knows it, else "".
func knownIcon(icon string) string {
	if icon != "" && collicons.Valid(icon) {
		return icon
	}
	return ""
}

// rankedIcons turns the model's keywords into icon names; a model failure gives
// an empty list (the picker then shows no suggestion row).
func rankedIcons(d serverDeps, c *gin.Context, in agent.IconInput, n int) []string {
	kws, err := iconKeywords(d, c.Request.Context(), in)
	if err != nil || len(kws) == 0 {
		return []string{}
	}
	return collicons.Rank(kws, n)
}

// handleIconSuggestions: POST /api/collections/:name/icon-suggestions. `_new`
// stands for a collection not created yet, named by the body's `name`.
func handleIconSuggestions(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Name string `json:"name"`
		}
		_ = c.ShouldBindJSON(&body)
		in := agent.IconInput{}
		if c.Param("name") == "_new" {
			in.Name = strings.TrimSpace(body.Name)
			if in.Name == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "name required"})
				return
			}
		} else {
			name, ok := resolveKnownCollection(c)
			if !ok {
				return
			}
			in.Name = name
			in.Instructions = ctxStoreFor(requestLogin(c)).ReadInstructions(name)
			in.Titles = recentCollectionTitles(d, requestLogin(c), name, iconTitlesMax)
		}
		c.JSON(http.StatusOK, gin.H{"icons": rankedIcons(d, c, in, iconSuggestionsMax)})
	}
}

// handleIconSearch: POST /api/icon-search {query} — the picker's fallback when
// its local (English) search finds little.
func handleIconSearch(d serverDeps) gin.HandlerFunc {
	return func(c *gin.Context) {
		var body struct {
			Query string `json:"query"`
		}
		_ = c.ShouldBindJSON(&body)
		q := strings.TrimSpace(body.Query)
		if q == "" {
			c.JSON(http.StatusBadRequest, gin.H{"error": "query required"})
			return
		}
		if r := []rune(q); len(r) > 200 {
			q = string(r[:200])
		}
		c.JSON(http.StatusOK, gin.H{"icons": rankedIcons(d, c, agent.IconInput{Query: q}, iconSearchMax)})
	}
}

// recentCollectionTitles returns the titles of the most recently used non-hidden
// sessions filed under collection (the caller's only in cookie mode).
func recentCollectionTitles(d serverDeps, login, collection string, max int) []string {
	if d.Registry == nil {
		return nil
	}
	var metas []*sessions.SessionMeta
	for _, m := range d.Registry.ListFor(login) {
		if m.Hidden || strings.TrimSpace(m.Title) == "" {
			continue
		}
		if strings.EqualFold(sessions.NormalizeCollectionName(m.Collection), collection) {
			metas = append(metas, m)
		}
	}
	sort.Slice(metas, func(i, j int) bool { return metas[i].LastUsedAt.After(metas[j].LastUsedAt) })
	var out []string
	for _, m := range metas {
		if len(out) == max {
			break
		}
		out = append(out, m.Title)
	}
	return out
}
