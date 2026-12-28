package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/store"
)

// The originals of the drafts in an account's Drafts folder are kept here,
// read ahead by the sync that finds them: 编辑草稿 opens one at once
// (OpenServerDraft) instead of waiting for the account's sync, a sign-in and
// the download. That takes a server where an edit is a new message at a new
// location (newRefOnEdit), so what one holds never changes.
const (
	draftOriginals   = 20       // the newest this many of an account
	draftOriginalMax = 10 << 20 // each at most this large; a larger one is downloaded when opened
	draftRoundMax    = 20 << 20 // read ahead in one round, so it does not hold up mail
	draftFailures    = 3        // downloads that may fail before the round gives up
)

// originalsDir holds the account's drafts' originals. RemoveAccount deletes
// the account's cache whole, and the orphan sweep leaves draftOriginalsDir be.
func (s *Service) originalsDir(accountID int64) string {
	return filepath.Join(s.dataDir, "cache", strconv.FormatInt(accountID, 10), draftOriginalsDir)
}

const draftOriginalsDir = "draft-originals"

// newRefOnEdit reports whether an edited draft gets a new location. Exchange
// changes it in place (Graph's immutable ids, EWS's ItemId), so a kept
// original could be an old version of it.
func newRefOnEdit(protocol string) bool {
	return protocol != auth.Graph && protocol != auth.EWS
}

// originalPath is where the original at the server location is kept.
func (s *Service) originalPath(accountID int64, at backend.Location) string {
	h := sha256.Sum256([]byte(string(at.Folder) + "\x00" + string(at.Ref)))
	return filepath.Join(s.originalsDir(accountID), hex.EncodeToString(h[:])+".eml")
}

// draftOriginal is the original kept for the server location, nil for none.
func (s *Service) draftOriginal(accountID int64, at backend.Location) []byte {
	raw, err := os.ReadFile(s.originalPath(accountID, at))
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		slog.Warn("kept draft not read", "account", accountID, "err", err)
	}
	if len(raw) == 0 {
		return nil // none, or too large to keep
	}
	return raw
}

// keepDraftOriginals reads ahead the newest drafts of the account's Drafts
// folder not kept yet, and removes the originals of those no longer among them.
func (s *Service) keepDraftOriginals(ctx context.Context, recv backend.Receiver, accountID int64) error {
	acc, err := s.account(ctx, accountID)
	if err != nil || !newRefOnEdit(acc.Receiving.Protocol) {
		return err
	}
	rows, err := s.db.Query(ctx, `SELECT f.server_ref, l.server_ref, m.size FROM messages m
		JOIN message_locations l ON l.message_id = m.id JOIN folders f ON f.id = l.folder_id
		WHERE f.account_id = ? AND COALESCE(NULLIF(f.role_override, ''), f.role) = 'drafts' AND l.shown AND l.server_ref IS NOT NULL AND m.content_hash IS NULL AND `+notServerDraft+`
		ORDER BY m.date DESC, m.id DESC LIMIT ?`, accountID, draftOriginals)
	if err != nil {
		return err
	}
	keep, spent, failed := map[string]bool{}, int64(0), 0
	for _, r := range rows.Values {
		at, size := location(r[0], r[1]), store.Int(r[2])
		path := s.originalPath(accountID, at)
		keep[filepath.Base(path)] = true
		if _, err := os.Stat(path); err == nil || size > draftOriginalMax || spent+size > draftRoundMax || failed == draftFailures {
			continue
		}
		n, err := s.keepOriginal(ctx, recv, at, path)
		spent += max(n, size) // a server may misstate its size
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil { // gone since the sync, say: what is no draft now still goes below
			failed++
			slog.Info("draft not read ahead", "account", accountID, "err", err)
		}
	}
	return dropOriginals(s.originalsDir(accountID), keep)
}

// keepOriginal downloads the original at at to path and reports its size. One
// too large leaves path empty, so it is not tried each round.
func (s *Service) keepOriginal(ctx context.Context, recv backend.Receiver, at backend.Location, path string) (int64, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	tmp, n, err := fetchPartFile(ctx, recv, attRow{at: at}, dir, draftOriginalMax)
	if errors.Is(err, ErrTooLarge) {
		return draftOriginalMax, os.WriteFile(path, nil, 0o600)
	}
	if err != nil {
		return 0, err
	}
	if err := os.Rename(tmp, path); err != nil {
		return n, errors.Join(err, os.Remove(tmp))
	}
	return n, nil
}

// dropOriginals removes the originals in dir that are not in keep.
func dropOriginals(dir string, keep map[string]bool) error {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".eml") && !keep[e.Name()] {
			err = errors.Join(err, os.Remove(filepath.Join(dir, e.Name())))
		}
	}
	return err
}
