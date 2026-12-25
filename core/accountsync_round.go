package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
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
		seen: make(map[string]syncSeen, len(local)), doc: mergeVaults(append(slices.Clone(found.docs), vaultDoc{Removed: st.Removed}))}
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
	st.Seen, st.Removed, st.Accounts, st.SyncedAt, st.Problem = r.seen, r.doc.Removed, len(r.doc.Accounts), r.now.Unix(), ""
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
		if !known {
			was = r.agreed(l, vaultEntry{})
		}
		r.seen[email] = was // removed on another device; this one keeps its copy, to itself
		return nil
	}
	same := inVault && sameServers(l.config, have.Config)
	later := func(err error) error { // leave it as it was: the next round looks again
		if known {
			r.seen[email] = was
		}
		if errors.Is(err, errSecretsChanged) { // by the user, this moment
			return nil
		}
		return err
	}
	if same {
		if err := r.have(ctx, &l, restored(l.secrets, have.Secrets, was)); err != nil {
			return later(err)
		}
	}
	var d pairResult
	if same && l.secrets != have.Secrets && l.config.Receiving.Auth != AuthOAuth {
		var err error
		if d, err = r.settle(ctx, &l, have, was, known); err != nil || d.again {
			return later(err)
		}
	} else {
		d.push, d.take = syncDirection(r.key, l, have, inVault, was, known, r.now)
		d.secrets = l.secrets
		if d.take {
			d.secrets = have.Secrets
		} else if same {
			d.secrets = completed(l.secrets, have.Secrets, signInUnknown)
		}
	}
	if !inVault && !d.push {
		return nil // no working sign-in to share yet
	}
	if d.take {
		if err := r.have(ctx, &l, d.secrets); err != nil {
			return later(err)
		}
	}
	d.push = d.push && !(same && d.secrets == have.Secrets)
	r.publish(email, l, have, inVault, was, known, d)
	r.seen[email] = r.seenAfter(l, r.doc.Accounts[email], was, known, d)
	return nil
}

// have gives l the secrets v, in the keychain too.
func (r *syncRound) have(ctx context.Context, l *localSyncAccount, v vaultSecrets) error {
	if v == l.secrets {
		return nil
	}
	if err := r.s.takeSecrets(ctx, l.id, l.secrets, v); err != nil {
		return err
	}
	l.secrets, l.receives, l.works = v, true, true // as far as is known; its worker finds out
	return nil
}

// seenAfter is what this device and the synced accounts agree on about l now.
func (r *syncRound) seenAfter(l localSyncAccount, have vaultEntry, was syncSeen, known bool, d pairResult) syncSeen {
	now := r.agreed(l, have)
	now.SecretsAt = max(was.SecretsAt, have.SecretsAt)
	now.Pair = r.pairOf(l, have)
	switch {
	case d.seen:
		now.PairAt = was.PairAt
	case d.retry:
		now.PairAt = r.now.UnixMilli()
	}
	if d.take {
		now.Tried = r.key.fingerprint(have.Secrets)
	}
	now.Tried = cmp.Or(now.Tried, was.Tried)
	if !l.works { // what changes here meanwhile is shared once it works
		now.Secrets = was.Secrets
		if known {
			now.Config, now.Servers = was.Config, was.Servers
		}
	}
	return now
}

// publish puts what l changes about its synced entry have into the doc.
func (r *syncRound) publish(email string, l localSyncAccount, have vaultEntry, inVault bool, was syncSeen, known bool, d pairResult) {
	newServers := !inVault || d.push && !sameServers(l.config, have.Config)
	switch {
	case d.push:
		have.Secrets, have.SecretsAt, have.Refused = d.secrets, r.after(have.SecretsAt, was.SecretsAt, r.doc.Removed[email]), false
	case d.theirs.refused(),
		!l.works && l.config.Receiving.Auth != AuthOAuth && l.secrets == have.Secrets && sameServers(l.config, have.Config):
		have.Refused = true
	}
	if newServers || known && l.works && was.Config != r.key.fingerprint(settingsOf(l.config)) {
		c := l.config
		if !newServers {
			c = withServers(c, have.Config) // whose secrets these are
		}
		have.Config, have.At = c, r.after(have.At, r.doc.Removed[email])
	}
	r.doc.Accounts[email] = have
	delete(r.doc.Removed, email)
}

// agreed is the state in which l and the synced entry e have met.
func (r *syncRound) agreed(l localSyncAccount, e vaultEntry) syncSeen {
	seen := syncSeen{Config: r.key.fingerprint(settingsOf(l.config)), Servers: r.key.fingerprint(serversOf(l.config)),
		Secrets: r.key.fingerprint(l.secrets), SecretsAt: e.SecretsAt, Broken: !l.works,
		Send: l.secrets.Send != "", Client: l.secrets.OAuthClient != ""}
	if l.secrets == e.Secrets {
		seen.Tried = seen.Secrets
	}
	return seen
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
		l.secrets, l.works = e.Secrets, true
		r.seen[email] = r.agreed(l, e)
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

// syncDirection decides, where settle does not, whether l's sign-in goes to
// the synced accounts (push) or theirs comes here (take): for OAuth, and for
// accounts whose servers differ.
//
// A working OAuth sign-in is never replaced, as each device's refresh token
// goes its own way once the provider rotates it; nor is a refused one reported
// (vaultEntry.Refused), or two devices would trade rotated tokens for ever.
func syncDirection(key syncKey, l localSyncAccount, have vaultEntry, inVault bool, was syncSeen, known bool, now time.Time) (push, take bool) {
	if !inVault {
		return l.receives, false
	}
	theirs, same := key.fingerprint(have.Secrets), sameServers(l.config, have.Config)
	oauth := l.config.Receiving.Auth == AuthOAuth
	switch {
	case same && l.secrets == have.Secrets:
		return false, false
	case !l.receives:
		return false, same && was.Tried != theirs
	case !l.works:
		return false, false // it still receives
	case !known:
		return false, false // whose is newer is unknown: keep it while it works
	case was.Servers != key.fingerprint(serversOf(l.config)): // edited here
		return oauth || have.SecretsAt <= was.SecretsAt, false
	case !same:
		return false, false // edited on another device; this one keeps its own
	}
	return was.Broken || have.SecretsAt < was.SecretsAt && was.Tried == key.fingerprint(l.secrets) || // or an old message was put back
		now.Sub(time.UnixMilli(have.SecretsAt)) > oauthRepublish, false
}

// serversOf is the part of an account that its secrets belong to.
func serversOf(c ExportedAccount) ExportedAccount { return withServers(ExportedAccount{}, c) }

// settingsOf is the rest of it.
func settingsOf(c ExportedAccount) ExportedAccount { return withServers(c, ExportedAccount{}) }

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
	if err := s.takeSecrets(ctx, acc.ID, vaultSecrets{}, e.Secrets); err != nil {
		return Account{}, err
	}
	return s.account(ctx, acc.ID)
}
