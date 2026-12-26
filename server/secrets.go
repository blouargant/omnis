package main

import (
	"errors"
	"log"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	toolkitagent "github.com/blouargant/omnis/agent"
	"github.com/blouargant/omnis/internal/scheduler"
	"github.com/blouargant/omnis/internal/secrets"
)

// registerSecretsRoutes mounts the management of the caller's saved passwords
// (internal/secrets). No route returns a password, and none approves a command:
// both would let a local program using the API get at one.
//
// vault_locked (a scheduled run is waiting) makes the owner's browsers ask for
// the passphrase; vault_changed closes that dialog once it is unlocked.
func registerSecretsRoutes(auth *gin.RouterGroup, d serverDeps) {
	store := d.Secrets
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
		schedules := []scheduledSecret{}
		if !v.Unlocked() && d.Scheduler != nil {
			login := requestLogin(c)
			for _, j := range d.Scheduler.List() {
				if login == "" || visibleTo(login, j.UserID) {
					schedules = appendScheduledSecret(schedules, j, names)
				}
			}
			sort.Slice(schedules, func(i, k int) bool { return schedules[i].NextRun.Before(schedules[k].NextRun) })
		}
		c.JSON(http.StatusOK, gin.H{"exists": v.Exists(), "unlocked": v.Unlocked(), "schedules": schedules, "needed": v.Needed(), "secrets": items})
	}
	// done answers a change with the new list, or its error.
	done := func(c *gin.Context, err error) {
		if err != nil {
			fail(c, err)
			return
		}
		list(c)
	}

	changed := func(c *gin.Context) {
		if d.PushEvents != nil {
			d.PushEvents.broadcastOwnedData("vault_changed", "", requestLogin(c), nil)
		}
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
		err := vault(c).Unlock(req.Passphrase)
		if err == nil {
			changed(c)
		}
		done(c, err)
	})
	g.POST("/lock", func(c *gin.Context) {
		vault(c).Lock()
		changed(c)
		list(c)
	})
	g.DELETE("/:name", func(c *gin.Context) { done(c, vault(c).Delete(c.Param("name"))) })
	g.DELETE("/:name/uses/:use", func(c *gin.Context) {
		done(c, vault(c).Revoke(c.Param("name"), c.Param("use")))
	})
}

// installVaultLockedHook makes a scheduled run that waits for the locked vault
// ask in its owner's browsers. It returns the func that removes the hook.
func installVaultLockedHook(d serverDeps) func() {
	toolkitagent.SetVaultLockedHook(func(sessionID string) {
		d.PushEvents.broadcastData("vault_locked", sessionID, nil)
	})
	toolkitagent.SetScheduledSecretHook(func(jobID, secret string) {
		if d.Scheduler != nil {
			d.Scheduler.NoteSecret(jobID, secret)
		}
	})
	return func() {
		toolkitagent.SetVaultLockedHook(nil)
		toolkitagent.SetScheduledSecretHook(nil)
	}
}

// scheduledSecret is an enabled scheduled task that needs the locked vault.
type scheduledSecret struct {
	ID      string    `json:"id"`
	Title   string    `json:"title"`
	NextRun time.Time `json:"next_run"`
	Secrets []string  `json:"secrets"`
}

// appendScheduledSecret adds j when it is due to use one of the saved
// passwords: one its earlier runs asked for or, for a task that never ran, one
// its prompt names.
func appendScheduledSecret(out []scheduledSecret, j scheduler.Job, saved []string) []scheduledSecret {
	if !j.Enabled {
		return out
	}
	wanted := j.Secrets
	if len(wanted) == 0 && j.LastRun.IsZero() && j.Runs == 0 {
		wanted = promptWords(j.Prompt)
	}
	var used []string
	for _, n := range saved {
		if slices.Contains(wanted, n) {
			used = append(used, n)
		}
	}
	if len(used) == 0 {
		return out
	}
	return append(out, scheduledSecret{ID: j.ID, Title: strings.TrimPrefix(scheduledTitle(j.Prompt), "⏰ "), NextRun: j.NextRun, Secrets: used})
}

// promptWords cuts a prompt into the words that could be a password's name.
func promptWords(prompt string) []string {
	words := strings.FieldsFunc(strings.ToLower(prompt), func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || strings.ContainsRune("._@-", r))
	})
	for i, w := range words {
		words[i] = strings.Trim(w, "._@-")
	}
	return words
}

// logLockedSchedules says at startup, for a server run without a browser, that
// scheduled tasks need the vault. A restart always locks it.
func logLockedSchedules(d serverDeps) {
	if d.Secrets == nil || d.Scheduler == nil {
		return
	}
	n := 0
	for _, j := range d.Scheduler.List() {
		names, _ := d.Secrets.In(userRoot(d.ownerRootLogin(userOrDefault(j.UserID)))).Names()
		n += len(appendScheduledSecret(nil, j, names))
	}
	if n > 0 {
		log.Printf("password vault locked: %d scheduled task(s) need it; unlock it in the web UI", n)
	}
}
