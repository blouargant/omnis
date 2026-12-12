package sessions

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/blouargant/omnis/internal/paths"
)

func convFileName(id string) string { return fmt.Sprintf("conversation_%s.json", id) }

// moveConversation sets the archive flags on a session's file and moves it to
// the archive (toArchive) or back to logs/. Idempotent. A missing file is a
// no-op. Caller must hold no lock; it takes convLock itself.
func moveConversation(id string, toArchive, withCollection bool) error {
	mu := convLock(id)
	mu.Lock()
	defer mu.Unlock()

	src := ConversationPath(id)
	if _, err := os.Stat(src); err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	f, err := loadForWrite(id)
	if err != nil {
		return err
	}
	prevArch, prevWith := f.Archived, f.ArchivedWithCollection
	f.Archived = toArchive
	f.ArchivedWithCollection = toArchive && withCollection

	dstDir := logsDir()
	if toArchive {
		dstDir = paths.ArchiveLogsDir()
	}
	dst := filepath.Join(dstDir, convFileName(id))
	// Write the updated content at the current location (atomic), then rename
	// across directories (same filesystem).
	if err := SaveConversationFile(id, f); err != nil {
		return err
	}
	if src == dst {
		return nil
	}
	// A failed move leaves the file where it was, with its previous flags.
	fail := func(err error) error {
		f.Archived, f.ArchivedWithCollection = prevArch, prevWith
		if serr := SaveConversationFile(id, f); serr != nil {
			log.Printf("sessions: restoring flags of %s after failed move: %v", id, serr)
		}
		return err
	}
	if err := os.MkdirAll(dstDir, 0755); err != nil {
		return fail(err)
	}
	// Never overwrite: an existing destination is set aside, not deleted.
	if _, err := os.Stat(dst); err == nil {
		if err := os.Rename(dst, fmt.Sprintf("%s.dup-%d", dst, time.Now().UnixNano())); err != nil {
			return fail(err)
		}
	}
	if err := os.Rename(src, dst); err != nil {
		return fail(err)
	}
	return nil
}

// ArchiveConversation marks a conversation archived and moves its file into
// logs/archive/. withCollection records that it was archived with its whole
// collection. Idempotent.
func ArchiveConversation(id string, withCollection bool) error {
	return moveConversation(id, true, withCollection)
}

// UnarchiveConversation is the inverse: it clears both flags and moves the
// file back into logs/.
func UnarchiveConversation(id string) error {
	return moveConversation(id, false, false)
}

// RepairConversationLocations reconciles the archive flag of every
// conversation with the directory its file lives in (the location wins), and
// resolves ids present in both directories by keeping the newer file and
// renaming the other to <name>.dup-<ts> (never deleting). Returns the number
// of files fixed (flags corrected or duplicates resolved).
func RepairConversationLocations() (fixed int) {
	active, archive := logsDir(), paths.ArchiveLogsDir()
	ids := map[string]bool{}
	for _, dir := range []string{active, archive} {
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			n := e.Name()
			if strings.HasPrefix(n, "conversation_") && strings.HasSuffix(n, ".json") {
				ids[strings.TrimSuffix(strings.TrimPrefix(n, "conversation_"), ".json")] = true
			}
		}
	}
	for id := range ids {
		func() {
			mu := convLock(id)
			mu.Lock()
			defer mu.Unlock()
			name := convFileName(id)
			ap, rp := filepath.Join(active, name), filepath.Join(archive, name)
			ai, aerr := os.Stat(ap)
			ri, rerr := os.Stat(rp)
			if aerr == nil && rerr == nil {
				loser := rp
				if ri.ModTime().After(ai.ModTime()) {
					loser = ap
				}
				if err := os.Rename(loser, fmt.Sprintf("%s.dup-%d", loser, time.Now().UnixNano())); err != nil {
					log.Printf("sessions: repair %s: %v", id, err)
					return
				}
				fixed++
			}
			f, err := LoadConversationFile(id)
			if err != nil || f == nil {
				return
			}
			inArchive := strings.HasPrefix(ConversationPath(id), archive+string(filepath.Separator))
			if f.Archived != inArchive {
				f.Archived = inArchive
				if !inArchive {
					f.ArchivedWithCollection = false
				}
				if err := SaveConversationFile(id, f); err != nil {
					log.Printf("sessions: repair %s: %v", id, err)
					return
				}
				fixed++
			}
		}()
	}
	return fixed
}
