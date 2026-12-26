package main

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/blouargant/omnis/internal/secrets"
)

// registerSecretsRoutes mounts the management of the caller's saved passwords
// (internal/secrets). No route returns a password, and none approves a command:
// both would let a local program using the API get at one.
func registerSecretsRoutes(auth *gin.RouterGroup, store *secrets.Store) {
	if store == nil {
		return
	}
	vault := func(c *gin.Context) *secrets.Vault { return store.In(userRoot(requestLogin(c))) }
	fail := func(c *gin.Context, err error) {
		code := http.StatusInternalServerError
		switch {
		case errors.Is(err, secrets.ErrBadPassphrase):
			code = http.StatusForbidden
		case errors.Is(err, secrets.ErrNotFound), errors.Is(err, secrets.ErrNoVault):
			code = http.StatusNotFound
		case errors.Is(err, secrets.ErrLocked):
			code = http.StatusConflict
		}
		c.JSON(code, gin.H{"error": err.Error()})
	}
	list := func(c *gin.Context) {
		v := vault(c)
		names, err := v.Names()
		if err != nil {
			fail(c, err)
			return
		}
		items := make([]gin.H, 0, len(names))
		for _, n := range names {
			item := gin.H{"name": n}
			// The approved commands are encrypted too: listed once unlocked.
			if e, err := v.Get(n); err == nil {
				uses := make([]gin.H, 0, len(e.Uses))
				for _, u := range e.Uses {
					uses = append(uses, gin.H{"id": u.ID, "command": u.Command, "dir": u.Dir, "added": u.Added})
				}
				item["uses"] = uses
			} else if !errors.Is(err, secrets.ErrLocked) {
				item["error"] = err.Error()
			}
			items = append(items, item)
		}
		c.JSON(http.StatusOK, gin.H{"exists": v.Exists(), "unlocked": v.Unlocked(), "secrets": items})
	}
	// done answers a change with the new list, or its error.
	done := func(c *gin.Context, err error) {
		if err != nil {
			fail(c, err)
			return
		}
		list(c)
	}

	g := auth.Group("/secrets")
	g.GET("", list)
	g.POST("/unlock", func(c *gin.Context) {
		var req struct {
			Passphrase string `json:"passphrase"`
		}
		if err := c.ShouldBindJSON(&req); err != nil {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON body"})
			return
		}
		done(c, vault(c).Unlock(req.Passphrase))
	})
	g.POST("/lock", func(c *gin.Context) {
		vault(c).Lock()
		list(c)
	})
	g.DELETE("/:name", func(c *gin.Context) { done(c, vault(c).Delete(c.Param("name"))) })
	g.DELETE("/:name/uses/:use", func(c *gin.Context) {
		done(c, vault(c).Revoke(c.Param("name"), c.Param("use")))
	})
}
