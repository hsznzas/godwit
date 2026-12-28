package core

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"sync"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// Watch covers the inbox alone on IMAP. What the user sends or drafts in
// another app lands in Sent and Drafts, which would wait for the next round
// of every folder, minutes away: a draft would still show long after it was
// sent. So these are watched too, on sessions of their own.

// ownPace: a change this soon after the last waits it out, so a folder that
// keeps changing (a draft another app saves as it is typed) brings a round
// each ownPace at most. Tests lower it.
var ownPace = 2 * time.Second

// ownFolders are the account's Sent and Drafts folders on the server, and
// those to watch: one of each role, however many folders a server or a name
// gives it, as each holds one of the few connections a server allows. Gmail's
// All Mail would not do for both: a draft that is sent may only change its
// labels there, and all mail that comes would wake it.
func (s *Service) ownFolders(ctx context.Context, accountID int64) (own, watch []backend.FolderRef) {
	rows, err := s.db.Query(ctx, `SELECT f.server_ref, f.id FROM folders f
		WHERE f.account_id = ? AND COALESCE(NULLIF(f.role_override, ''), f.role) IN ('sent', 'drafts') AND f.server_ref IS NOT NULL ORDER BY f.id`, accountID)
	if err != nil {
		slog.Warn("own folders not read", "account", accountID, "err", err)
		return nil, nil
	}
	refs := map[int64]backend.FolderRef{}
	for _, r := range rows.Values {
		ref := backend.FolderRef(store.Str(r[0]))
		refs[store.Int(r[1])], own = ref, append(own, ref)
	}
	for _, role := range []string{"sent", "drafts"} {
		if id, _, err := mailsync.RoleFolder(ctx, s.db, accountID, role); err == nil && refs[id] != "" {
			watch = append(watch, refs[id])
		}
	}
	return own, watch
}

// ownStart is how long a round waits for the watches of watchOwn to start, so
// that it covers what changed before them. One that takes longer brings a
// round of its own.
const ownStart = 5 * time.Second

// watchOwn watches the account's Sent and Drafts folders until ctx ends, on
// goroutines of wg, calling wake with them for each change and once as each
// watch starts, for what changed before it. It returns once they started or
// failed to, or after ownStart; false when there is no such folder yet. One
// that cannot be watched waits for the rounds of every folder.
func (s *Service) watchOwn(ctx context.Context, id int64, wg *sync.WaitGroup, wake func([]backend.FolderRef)) bool {
	if acc, err := s.account(ctx, id); err != nil || acc.Receiving.Protocol != auth.IMAP {
		return true // what the others push covers every folder, or nothing can be
	}
	own, watch := s.ownFolders(ctx, id)
	if len(own) == 0 {
		return false
	}
	started := make(chan struct{}, len(watch))
	for _, ref := range watch {
		wg.Go(func() {
			start := sync.OnceFunc(func() { started <- struct{}{} })
			defer start()
			pace := paced(ctx, ownPace, func() { wake(own) })
			for s.watchFolder(ctx, id, ref, func() { pace(); start() }) {
				start() // a round need not wait for the next try
				if !waitOrWake(ctx, ownRetry, nil) {
					return
				}
			}
		})
	}
	t := time.NewTimer(ownStart)
	defer t.Stop()
	for range watch {
		select {
		case <-started:
		case <-t.C:
			return true
		case <-ctx.Done():
			return true
		}
	}
	return true
}

// ownRetry is how long a folder's watch that failed waits to try again. Tests
// lower it.
var ownRetry = 30 * time.Second

// watchFolder watches the folder on a connection of its own until ctx ends or
// it fails, and reports whether trying again may help.
func (s *Service) watchFolder(ctx context.Context, id int64, ref backend.FolderRef, wake func()) (again bool) {
	recv, release, err := s.dial(ctx, id, true)
	if err != nil {
		// The account's own rounds report it. A refusal is not asked for again
		// and again: the next Watch session tries.
		return ctx.Err() == nil && !errors.Is(err, backend.ErrAuthFailed)
	}
	defer release()
	fw, ok := recv.(backend.FolderWatcher)
	if !ok {
		return false
	}
	err = fw.WatchFolder(ctx, ref, wake)
	if ctx.Err() != nil || errors.Is(err, backend.ErrUnsupported) {
		return false
	}
	slog.Info("could not watch a folder for changes", "account", id, "err", err)
	return true
}

// paced is f, called at most once each d: a call sooner than that after the
// last is made when d is over, once for however many came.
func paced(ctx context.Context, d time.Duration, f func()) func() {
	var mu sync.Mutex
	var last time.Time
	waiting := false
	return func() {
		mu.Lock()
		defer mu.Unlock()
		if waiting {
			return
		}
		left := d - time.Since(last)
		if last.IsZero() || left <= 0 {
			last = time.Now()
			f()
			return
		}
		waiting = true
		time.AfterFunc(left, func() {
			mu.Lock()
			defer mu.Unlock()
			waiting, last = false, time.Now()
			if ctx.Err() == nil {
				f()
			}
		})
	}
}

// onlyOf are refs that are among own.
func onlyOf(refs, own []backend.FolderRef) []backend.FolderRef {
	return slices.DeleteFunc(slices.Clone(refs), func(f backend.FolderRef) bool { return !slices.Contains(own, f) })
}
