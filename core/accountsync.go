package core

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"slices"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/store"
	"github.com/zalando/go-keyring"
)

// Account sync (同步账户): the user's accounts and their sign-ins, encrypted,
// in a folder of one account's own mailbox (the main account). Another device
// that has the main account and the recovery code gets the others.
//
// Off until the user turns it on. Removing an account on one device takes it
// out of the synced accounts but removes no device's copy.

var (
	// ErrAccountSyncOff refuses a call that needs account sync turned on.
	ErrAccountSyncOff = errors.New("account sync is off")
	// ErrAccountSyncExists refuses to start over synced accounts the mailbox already has.
	ErrAccountSyncExists = errors.New("this mailbox already has synced accounts")
	// ErrAccountSyncNone means the mailbox has no synced accounts to join.
	ErrAccountSyncNone = errors.New("this mailbox has no synced accounts")
	// ErrAccountSyncUnsupported means the account's server cannot keep synced accounts (it is not IMAP).
	ErrAccountSyncUnsupported = errors.New("only an IMAP account can keep the synced accounts")
	errAccountSyncOn          = errors.New("account sync is already on")
	errSecretsChanged         = errors.New("the account's credentials changed meanwhile")
)

const (
	accountSyncKey = "account_sync" // its settings row
	// accountSyncEvery is how often a device looks for the others' changes.
	accountSyncEvery = 10 * time.Minute
	// accountSyncSettle waits out a burst of account changes, such as a sign-in's.
	accountSyncSettle = 5 * time.Second
	// oauthRepublish is how old a synced refresh token may get before a device
	// whose own works replaces it: providers rotate them, and end unused ones.
	oauthRepublish = 7 * 24 * time.Hour
)

// AccountSyncStatus is account sync as it stands on this device.
type AccountSyncStatus struct {
	On        bool   `json:"on"`
	AccountID int64  `json:"account_id,omitempty"` // the main account
	Email     string `json:"email,omitempty"`
	Accounts  int    `json:"accounts,omitempty"` // synced, the main one included
	SyncedAt  int64  `json:"synced_at,omitempty"`
	// Problem is why the last round failed: "", code, none, unsupported or failed.
	Problem string `json:"problem,omitempty"`
}

// accountSyncState is the settings row. Seen is what this device and the
// synced accounts last agreed on, by address.
type accountSyncState struct {
	Account  int64               `json:"account"`
	Email    string              `json:"email"`
	SyncedAt int64               `json:"synced_at"`
	Accounts int                 `json:"accounts"`
	Problem  string              `json:"problem"`
	Seen     map[string]syncSeen `json:"seen"`
	// Removed are the removals this device knows of, so an old message put
	// back does not undo them.
	Removed map[string]int64 `json:"removed,omitempty"`
}

// syncSeen holds fingerprints (syncKey.fingerprint), never the values.
type syncSeen struct {
	Config  string `json:"config"`
	Servers string `json:"servers"` // serversOf the config
	Secrets string `json:"secrets"` // this device's
	// Tried are the synced secrets this device last had as its own, and
	// SecretsAt the newest it has seen (vaultEntry.SecretsAt).
	Tried     string `json:"tried"`
	SecretsAt int64  `json:"secrets_at"`
	Broken    bool   `json:"broken,omitempty"`
	// Pair is what settle last looked at (pairOf), and PairAt when, unless
	// that settled it.
	Pair   string `json:"pair,omitempty"`
	PairAt int64  `json:"pairAt,omitempty"`
	// Send and Client are whether this device had those secrets: one missing
	// now was lost, one it never had is not needed.
	Send   bool `json:"send,omitempty"`
	Client bool `json:"client,omitempty"`
}

// localSyncAccount is an account of this device as account sync sees it.
type localSyncAccount struct {
	id      int64
	config  ExportedAccount
	secrets vaultSecrets
	// receives means its credentials are there and the server takes them,
	// works that the sending server does too.
	receives, works bool
}

func (s *Service) accountSyncUser() string { return s.installID + "/account-sync" }

func (s *Service) loadAccountSync(ctx context.Context) (st accountSyncState, on bool, err error) {
	rows, err := s.db.Query(ctx, "SELECT value FROM settings WHERE key = ?", accountSyncKey)
	if err != nil || len(rows.Values) == 0 {
		return st, false, err
	}
	err = json.Unmarshal([]byte(store.Str(rows.Values[0][0])), &st)
	return st, err == nil, err
}

func (s *Service) saveAccountSync(ctx context.Context, st accountSyncState) error {
	b, err := json.Marshal(st)
	if err != nil {
		return err
	}
	_, err = s.db.Execute(ctx, `INSERT INTO settings(key, value) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`, accountSyncKey, string(b))
	return err
}

func (s *Service) forgetAccountSync(ctx context.Context) error {
	if _, err := s.db.Execute(ctx, "DELETE FROM settings WHERE key = ?", accountSyncKey); err != nil {
		return err
	}
	if err := keychainDelete(s.accountSyncUser()); err != nil && !errors.Is(err, keyring.ErrNotFound) {
		return err
	}
	return nil
}

// AccountSyncStatus reports account sync on this device. It asks no server.
func (s *Service) AccountSyncStatus(ctx context.Context) (AccountSyncStatus, error) {
	st, on, err := s.loadAccountSync(ctx)
	if err != nil || !on {
		return AccountSyncStatus{}, err
	}
	return AccountSyncStatus{On: true, AccountID: st.Account, Email: st.Email, Accounts: st.Accounts, SyncedAt: st.SyncedAt, Problem: st.Problem}, nil
}

// AccountSyncCode is the recovery code, for the user to read again.
func (s *Service) AccountSyncCode(ctx context.Context) (string, error) {
	if _, on, err := s.loadAccountSync(ctx); err != nil || !on {
		return "", errors.Join(err, ErrAccountSyncOff)
	}
	return keychainGet(s.accountSyncUser())
}

// EnableAccountSync makes accountID the main account: every account's settings
// and sign-ins go, encrypted, to its mailbox, now and as they change. It
// returns the recovery code. ErrAccountSyncExists: the mailbox already has
// synced accounts; replace deletes them and starts anew.
func (s *Service) EnableAccountSync(ctx context.Context, accountID int64, replace bool) (string, error) {
	code, key, err := parseSyncCode(newSyncCode())
	if err != nil {
		return "", err
	}
	_, err = s.startAccountSync(ctx, "EnableAccountSync", accountID, code, key, true, replace, func(found vaultRead) error {
		if len(found.opened)+len(found.locked) > 0 && !replace {
			return ErrAccountSyncExists
		}
		return nil
	})
	return code, err
}

// JoinAccountSync connects this device to the synced accounts in accountID's
// mailbox with their recovery code, and returns the accounts it added.
func (s *Service) JoinAccountSync(ctx context.Context, accountID int64, code string) ([]Account, error) {
	code, key, err := parseSyncCode(code)
	if err != nil {
		return nil, err
	}
	return s.startAccountSync(ctx, "JoinAccountSync", accountID, code, key, false, false, func(found vaultRead) error {
		switch {
		case len(found.docs) > 0:
			return nil
		case len(found.locked) > 0:
			return ErrAccountSyncCode
		}
		return ErrAccountSyncNone
	})
}

// startAccountSync turns account sync on if check accepts what the mailbox
// holds, and runs the first round. anew is with a
// new code; replace deletes what key does not open.
func (s *Service) startAccountSync(ctx context.Context, action string, accountID int64, code string, key syncKey, anew, replace bool, check func(vaultRead) error) ([]Account, error) {
	ctx, end, err := s.begin(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer end()
	s.accountSyncMu.Lock()
	defer s.accountSyncMu.Unlock()

	if _, on, err := s.loadAccountSync(ctx); err != nil || on {
		return nil, cmp.Or(err, errAccountSyncOn)
	}
	acc, err := s.account(ctx, accountID)
	if err != nil {
		return nil, err
	}
	vault, release, err := s.dialVault(ctx, accountID)
	if err != nil {
		return nil, err
	}
	defer release()
	found, err := readVault(ctx, vault, key, acc.Email)
	if err != nil {
		return nil, err
	}
	if err := check(found); err != nil {
		return nil, err
	}
	// The user's click allowed this and the later rounds' uploads (ADR 0003).
	if err := s.auditAPI(ctx, action, accountID, acc.Receiving.Host); err != nil {
		return nil, err
	}
	if err := keychainSet(s.accountSyncUser(), code); err != nil {
		return nil, err
	}
	st := accountSyncState{Account: accountID, Email: acc.Email}
	added, err := s.accountSyncRound(ctx, vault, key, &st, found)
	if err != nil {
		if anew { // a message whose reply was lost would be one nobody has the code for
			if eerr := s.eraseVault(ctx, st); eerr != nil {
				slog.Warn("could not remove unfinished synced accounts", "account", accountID, "err", eerr)
			}
		}
		return added, errors.Join(err, s.forgetAccountSync(context.WithoutCancel(ctx)))
	}
	if !replace {
		return added, nil
	}
	if err := vault.RemoveVault(ctx, found.locked); err != nil {
		slog.Warn("could not remove replaced synced accounts", "account", accountID, "err", err)
	}
	return added, nil
}

// DisableAccountSync turns account sync off on this device; the accounts
// stay. erase also deletes the synced accounts from the mailbox.
func (s *Service) DisableAccountSync(ctx context.Context, erase bool) error {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return err
	}
	defer end()
	s.accountSyncMu.Lock()
	defer s.accountSyncMu.Unlock()
	st, on, err := s.loadAccountSync(ctx)
	if err != nil || !on {
		return err
	}
	if erase {
		if err := s.eraseVault(ctx, st); err != nil {
			return err
		}
	}
	return s.forgetAccountSync(ctx)
}

func (s *Service) eraseVault(ctx context.Context, st accountSyncState) error {
	key, err := s.accountSyncSecret()
	if err != nil {
		return err
	}
	vault, release, err := s.dialVault(ctx, st.Account)
	if err != nil {
		return err
	}
	defer release()
	tried := map[backend.Location]bool{}
	for {
		found, err := readVault(ctx, vault, key, st.Email) // the newest of them
		if err != nil || len(found.opened) == 0 {
			return err // locked ones are another device's, under a newer code
		}
		for _, at := range found.opened {
			if tried[at] {
				return errors.New("the server does not delete the synced accounts")
			}
			tried[at] = true
		}
		if err := vault.RemoveVault(ctx, found.opened); err != nil {
			return err
		}
	}
}

func (s *Service) accountSyncSecret() (syncKey, error) {
	code, err := keychainGet(s.accountSyncUser())
	if err != nil {
		return syncKey{}, err
	}
	_, key, err := parseSyncCode(code)
	return key, err
}

// SyncAccounts runs a round of account sync now and returns the accounts it
// added; ErrAccountSyncOff when it is off.
func (s *Service) SyncAccounts(ctx context.Context) ([]Account, error) {
	ctx, end, err := s.begin(ctx, 0)
	if err != nil {
		return nil, err
	}
	defer end()
	s.accountSyncMu.Lock()
	defer s.accountSyncMu.Unlock()
	st, on, err := s.loadAccountSync(ctx)
	if err != nil {
		return nil, err
	}
	if !on {
		return nil, ErrAccountSyncOff
	}
	if _, err := s.account(ctx, st.Account); errors.Is(err, ErrAccountNotFound) {
		return nil, s.forgetAccountSync(ctx) // the main account was removed here: this device leaves
	}
	added, err := s.syncAccounts(ctx, &st)
	if err != nil && ctx.Err() == nil {
		st.Problem = accountSyncProblem(err)
		err = errors.Join(err, s.saveAccountSync(ctx, st))
	}
	return added, err
}

func accountSyncProblem(err error) string {
	switch {
	case errors.Is(err, ErrAccountSyncCode):
		return "code"
	case errors.Is(err, ErrAccountSyncNone):
		return "none"
	case errors.Is(err, ErrAccountSyncUnsupported):
		return "unsupported"
	}
	return "failed"
}

func (s *Service) syncAccounts(ctx context.Context, st *accountSyncState) ([]Account, error) {
	key, err := s.accountSyncSecret()
	if err != nil {
		return nil, err
	}
	vault, release, err := s.dialVault(ctx, st.Account)
	if err != nil {
		return nil, err
	}
	defer release()
	found, err := readVault(ctx, vault, key, st.Email)
	if err != nil {
		return nil, err
	}
	if len(found.docs) == 0 {
		if len(found.locked) > 0 {
			return nil, ErrAccountSyncCode // another device started anew with another code
		}
		return nil, ErrAccountSyncNone // the user erased them: do not bring them back
	}
	return s.accountSyncRound(ctx, vault, key, st, found)
}

// dialVault signs in to the main account's mailbox.
func (s *Service) dialVault(ctx context.Context, accountID int64) (backend.VaultStore, func(), error) {
	recv, release, err := s.dialAccount(ctx, accountID)
	if err != nil {
		return nil, nil, err
	}
	vault, ok := recv.(backend.VaultStore)
	if !ok {
		release()
		return nil, nil, ErrAccountSyncUnsupported
	}
	return vault, release, nil
}

// vaultRead is what the vault folder holds: the docs key opens, where they
// are, and where the ones it does not open are.
type vaultRead struct {
	docs           []vaultDoc
	opened, locked []backend.Location
}

func readVault(ctx context.Context, vault backend.VaultStore, key syncKey, email string) (vaultRead, error) {
	raws, err := vault.ReadVault(ctx)
	if err == nil && len(raws) == 0 {
		raws, err = vault.ReadVault(ctx) // another device may just have replaced the one listed
	}
	if errors.Is(err, backend.ErrVaultUnsupported) {
		return vaultRead{}, ErrAccountSyncUnsupported
	}
	if err != nil {
		return vaultRead{}, err
	}
	var out vaultRead
	// In one order everywhere: two devices that drop duplicates keep the same one.
	for _, at := range slices.SortedFunc(maps.Keys(raws), func(a, b backend.Location) int { return cmp.Compare(a.Ref, b.Ref) }) {
		raw := raws[at]
		doc, err := openVault(key, email, raw)
		switch {
		case errors.Is(err, errVaultMessage):
			continue // someone's mail: not account sync's to touch
		case errors.Is(err, ErrAccountSyncCode):
			out.locked = append(out.locked, at)
		case err != nil:
			return vaultRead{}, err
		default:
			out.docs, out.opened = append(out.docs, doc), append(out.opened, at)
		}
	}
	return out, nil
}

// localSyncAccounts are this device's mail accounts by address, with their
// secrets. A keychain that cannot be read fails the round: nothing may take a
// locked keychain for missing passwords.
func (s *Service) localSyncAccounts(ctx context.Context) (map[string]localSyncAccount, error) {
	accs, err := s.ListAccounts(ctx)
	if err != nil {
		return nil, err
	}
	data, err := s.ExportAccounts(ctx)
	if err != nil {
		return nil, err
	}
	var exported AccountExport
	if err := json.Unmarshal(data, &exported); err != nil {
		return nil, err
	}
	configs := make(map[string]ExportedAccount, len(exported.Accounts))
	for _, ea := range exported.Accounts {
		ea.IsDefault = false // each device has its own
		ea.Signature = nil   // its images would make every synced copy megabytes long
		configs[syncEmail(ea.Email)] = ea
	}
	out := make(map[string]localSyncAccount, len(accs))
	for _, acc := range accs {
		config, ok := configs[syncEmail(acc.Email)]
		if !ok {
			continue // a local archive
		}
		secrets, err := s.readSecrets(acc.ID)
		if err != nil {
			return nil, err
		}
		out[syncEmail(acc.Email)] = localSyncAccount{id: acc.ID, config: config, secrets: secrets,
			receives: secrets.Main != "" && (acc.Status != "reauth_required" || acc.SendRefused),
			works:    secrets.Main != "" && acc.Status != "reauth_required"}
	}
	return out, nil
}

func (s *Service) readSecrets(id int64) (v vaultSecrets, err error) {
	for _, e := range []struct {
		user string
		to   *string
	}{{s.keyringUser(id), &v.Main}, {s.sendUser(id), &v.Send}, {s.oauthClientUser(id), &v.OAuthClient}} {
		got, err := keychainGet(e.user)
		if err != nil && !errors.Is(err, keyring.ErrNotFound) {
			return vaultSecrets{}, err
		}
		*e.to = got
	}
	return v, nil
}

// takeSecrets saves synced sign-ins as the account's own and wakes it. One the
// server refuses becomes reauth_required as any other would. errSecretsChanged:
// they are no longer had, the ones the round read, and stay.
func (s *Service) takeSecrets(ctx context.Context, id int64, had, v vaultSecrets) error {
	ctx, end, err := s.begin(ctx, id) // removing the account waits, and then deletes these too
	if err != nil {
		return err
	}
	defer end()
	if _, err := s.account(ctx, id); err != nil {
		return err
	}
	sem := s.refreshLock(id) // no refresh with the old token may finish after the swap
	select {
	case sem <- struct{}{}:
		defer func() { <-sem }()
	case <-ctx.Done():
		return ctx.Err()
	}
	before, err := s.readSecrets(id)
	if err != nil {
		return err
	}
	if before != had {
		return errSecretsChanged
	}
	if err := s.writeSecrets(id, v); err != nil {
		return errors.Join(fmt.Errorf("save synced credentials: %w", err), s.writeSecrets(id, before)) // never half of each
	}
	return s.credentialsUpdated(ctx, id, nil)
}

func (s *Service) writeSecrets(id int64, v vaultSecrets) error {
	for _, e := range [][2]string{{s.sendUser(id), v.Send}, {s.oauthClientUser(id), v.OAuthClient}, {s.keyringUser(id), v.Main}} {
		var err error
		if e[1] != "" {
			err = keychainSet(e[0], e[1])
		} else if err = keychainDelete(e[0]); errors.Is(err, keyring.ErrNotFound) {
			err = nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// startAccountSyncLoop runs account sync in the background while it is on:
// soon after an account changes here, and every accountSyncEvery for the
// other devices' changes.
func (s *Service) startAccountSyncLoop() {
	_, _ = keychainGet(s.accountSyncUser()) // primes Redact
	if !s.opts.AutoSync {
		return
	}
	ctx, end, err := s.begin(context.Background(), 0)
	if err != nil {
		return
	}
	changes, unsubscribe := s.Subscribe()
	go func() {
		defer end()
		defer unsubscribe()
		next := time.NewTimer(accountSyncSettle)
		defer next.Stop()
		soon := true
		for {
			select {
			case <-ctx.Done():
				return
			case ev, ok := <-changes:
				if !ok {
					return
				}
				if ev.Type == events.AccountsChanged && !soon {
					soon = true
					next.Reset(accountSyncSettle)
				}
			case <-next.C:
				if _, err := s.SyncAccounts(ctx); err != nil && !errors.Is(err, ErrAccountSyncOff) && ctx.Err() == nil {
					slog.Warn("account sync failed", "err", err)
				}
				soon = false
				next.Reset(accountSyncEvery)
			}
		}
	}()
}
