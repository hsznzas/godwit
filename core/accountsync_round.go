package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"maps"
	"reflect"
	"slices"
	"time"

	"github.com/godwit-email/godwit/backend"
)

// A round of account sync: a three-way merge, by address, of this device's
// accounts, the synced ones, and what the two last agreed on (syncSeen).

type syncRound struct {
	s     *Service
	key   syncKey
	now   time.Time
	first bool // this device's first round: it knows nothing yet
	was   map[string]syncSeen
	seen  map[string]syncSeen
	doc   vaultDoc
}

// accountSyncRound brings this device and the synced accounts together, and
// saves st. The new message is stored before the ones it replaces go.
func (s *Service) accountSyncRound(ctx context.Context, vault backend.VaultStore, key syncKey, st *accountSyncState, found vaultRead) ([]Account, error) {
	local, err := s.localSyncAccounts(ctx)
	if err != nil {
		return nil, err
	}
	r := &syncRound{s: s, key: key, now: time.Now(), first: st.Seen == nil, was: st.Seen,
		seen: make(map[string]syncSeen, len(local)), doc: mergeVaults(found.docs)}
	for email, l := range local {
		if err := r.mergeLocal(ctx, email, l); err != nil {
			return nil, err
		}
	}
	added, err := r.addMissing(ctx, local)
	if err != nil {
		return added, err
	}
	if err := r.store(ctx, vault, st, found); err != nil {
		return added, err
	}
	st.Seen, st.Accounts, st.SyncedAt, st.Problem = r.seen, len(r.doc.Accounts), r.now.Unix(), ""
	return added, s.saveAccountSync(ctx, *st)
}

// after is a time for a change that replaces those of times: later than each,
// whatever this device's clock says.
func (r *syncRound) after(times ...int64) int64 {
	return max(r.now.UnixMilli(), slices.Max(times)+1)
}

func (r *syncRound) mergeLocal(ctx context.Context, email string, l localSyncAccount) error {
	have, inVault := r.doc.Accounts[email]
	was, known := r.was[email]
	if removed := r.doc.Removed[email]; !inVault && removed != 0 && (known || r.first) {
		r.seen[email] = was // removed on another device; this one keeps its copy, to itself
		return nil
	}
	push, take := syncDirection(r.key, l, have, inVault, was, known, r.now)
	if !inVault && !push {
		return nil // no working sign-in to share yet
	}
	if take {
		if err := r.s.takeSecrets(ctx, l.id, have.Secrets); err != nil {
			return err
		}
		l.secrets, l.works = have.Secrets, true
	}
	if push {
		have.Secrets, have.SecretsAt = l.secrets, r.after(have.SecretsAt, was.SecretsAt, r.doc.Removed[email])
	}
	config := r.key.fingerprint(l.config)
	if !inVault || known && l.works && was.Config != config {
		c := l.config
		if !push {
			c = withServers(c, have.Config) // whose secrets these are
		}
		have.Config, have.At = c, r.after(have.At, r.doc.Removed[email])
	}
	r.doc.Accounts[email] = have
	delete(r.doc.Removed, email)

	now := syncSeen{Config: config, Servers: r.key.fingerprint(serversOf(l.config)), Secrets: r.key.fingerprint(l.secrets),
		Tried: was.Tried, SecretsAt: max(was.SecretsAt, have.SecretsAt), Broken: !l.works}
	if now.Secrets == r.key.fingerprint(have.Secrets) {
		now.Tried = now.Secrets
	}
	if !l.works { // what changes here meanwhile is shared once it works
		now.Secrets = was.Secrets
		if known {
			now.Config, now.Servers = was.Config, was.Servers
		}
	}
	r.seen[email] = now
	return nil
}

// addMissing adds the synced accounts this device lacks, and records the
// removal of those it had.
func (r *syncRound) addMissing(ctx context.Context, local map[string]localSyncAccount) ([]Account, error) {
	var added []Account
	for _, email := range slices.Sorted(maps.Keys(r.doc.Accounts)) {
		e := r.doc.Accounts[email]
		if _, here := local[email]; here {
			continue
		}
		if _, known := r.was[email]; known {
			r.doc.Removed[email] = max(r.now.UnixMilli(), e.changedAt())
			delete(r.doc.Accounts, email)
			continue
		}
		acc, err := r.s.addSyncedAccount(ctx, e)
		if err != nil {
			slog.Warn("could not add a synced account", "err", err)
			continue // the others still come; the next round tries it again
		}
		added = append(added, acc)
	}
	if len(added) == 0 {
		return nil, nil
	}
	local, err := r.s.localSyncAccounts(ctx) // as this device exports them: the agreed state
	if err != nil {
		return added, err
	}
	for _, acc := range added {
		email := syncEmail(acc.Email)
		e, l := r.doc.Accounts[email], local[email]
		secrets := r.key.fingerprint(e.Secrets)
		r.seen[email] = syncSeen{Config: r.key.fingerprint(l.config), Servers: r.key.fingerprint(serversOf(l.config)),
			Secrets: secrets, Tried: secrets, SecretsAt: e.SecretsAt}
	}
	return added, nil
}

// store writes the merged accounts unless a message already says the same,
// and removes the other messages.
func (r *syncRound) store(ctx context.Context, vault backend.VaultStore, st *accountSyncState, found vaultRead) error {
	stale := found.opened
	same := slices.IndexFunc(found.docs, func(d vaultDoc) bool { return reflect.DeepEqual(mergeVaults([]vaultDoc{d}), r.doc) })
	if same >= 0 {
		stale = slices.Delete(slices.Clone(stale), same, same+1)
	} else {
		raw, err := sealVault(r.key, st.Email, r.doc, r.now)
		if err != nil {
			return err
		}
		if err := vault.WriteVault(ctx, raw); err != nil {
			return fmt.Errorf("store the synced accounts: %w", err)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	if err := vault.RemoveVault(ctx, stale); err != nil {
		slog.Warn("could not remove older synced accounts", "account", st.Account, "err", err) // the next round tries again
	}
	return nil
}

// syncDirection decides whether l's sign-in goes to the synced accounts (push)
// or theirs comes here (take).
//
// A working sign-in gives way only to a password changed since this device
// last looked: never to an older one, and OAuth's never, as each device's
// refresh token goes its own way once the provider rotates it. A password
// changed on both sides since is left alone on both: which is right shows when
// the server refuses one, and that device then takes the other.
func syncDirection(key syncKey, l localSyncAccount, have vaultEntry, inVault bool, was syncSeen, known bool, now time.Time) (push, take bool) {
	if !inVault {
		return l.works, false
	}
	theirs := key.fingerprint(have.Secrets)
	mine, same := key.fingerprint(l.secrets), sameServers(l.config, have.Config)
	theirsNew := have.SecretsAt > was.SecretsAt
	oauth := l.config.Receiving.Auth == AuthOAuth
	switch {
	case same && mine == theirs:
		return false, false
	case !l.works:
		return false, same && (was.Tried != theirs || l.secrets.Main == "")
	case !known:
		return false, false // whose is newer is unknown: keep it while it works
	case was.Servers != key.fingerprint(serversOf(l.config)): // edited here
		return oauth || !theirsNew, false
	case !same:
		return false, false // edited on another device; this one keeps its own
	case oauth:
		return was.Broken || now.Sub(time.UnixMilli(have.SecretsAt)) > oauthRepublish, false
	case was.Secrets != mine: // changed here
		return !theirsNew, false
	}
	return false, theirsNew
}

// serversOf is the part of an account that its secrets belong to.
func serversOf(c ExportedAccount) ExportedAccount { return withServers(ExportedAccount{}, c) }

func withServers(c, from ExportedAccount) ExportedAccount {
	c.Provider, c.Username, c.SendUsername, c.OAuthClientID = from.Provider, from.Username, from.SendUsername, from.OAuthClientID
	c.Receiving, c.Sending = from.Receiving, from.Sending
	return c
}

func sameServers(a, b ExportedAccount) bool { return reflect.DeepEqual(serversOf(a), serversOf(b)) }

// addSyncedAccount adds a synced account and signs it in.
func (s *Service) addSyncedAccount(ctx context.Context, e vaultEntry) (Account, error) {
	data, err := json.Marshal(AccountExport{Version: AccountExportVersion, Accounts: []ExportedAccount{e.Config}})
	if err != nil {
		return Account{}, err
	}
	res, err := s.ImportAccounts(ctx, data)
	if err != nil {
		return Account{}, err
	}
	if len(res.Imported) != 1 {
		return Account{}, ErrAccountExists // the user added it this moment
	}
	acc := res.Imported[0]
	if err := s.takeSecrets(ctx, acc.ID, e.Secrets); err != nil {
		return Account{}, err
	}
	return s.account(ctx, acc.ID)
}
