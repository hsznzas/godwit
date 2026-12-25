package core

import (
	"cmp"
	"context"
	"time"

	"github.com/godwit-email/godwit/backend/conn"
)

// Which of two passwords is right, this device's or the synced one, only the
// server knows: the account's status may be old, a refusal its bad moment, and
// no device can tell whose change came last. So a device whose password differs
// signs in with both, and gives up none that works. What the server settles is
// not asked again; the rest is, every settleRetry, as a server that keeps
// seeing refused logins may lock the account.

const settleRetry = time.Hour

type signInResult int

const (
	signInUnknown     signInResult = iota // offline, or a server in trouble
	signInRefused                         // by the receiving server
	signInReceives                        // sending could not be told
	signInSendRefused                     // receives, but the sending server refuses it
	signInOK
)

// receives is whether the main password is good.
func (r signInResult) receives() bool { return r >= signInReceives }

func (r signInResult) refused() bool { return r == signInRefused || r == signInSendRefused }

// signInWith tries v on the account's own servers.
func (s *Service) signInWith(ctx context.Context, id int64, v vaultSecrets) (signInResult, error) {
	acc, err := s.account(ctx, id)
	if err != nil {
		return signInUnknown, err
	}
	in := serverInput(acc.Email, acc.servers())
	in.Password, in.SendPassword = v.Main, v.Send
	rep, err := s.check(ctx, in, "")
	refusedAt := func(step int) bool { return len(rep.Steps) > step && rep.Steps[step].Kind == conn.FailureAuth }
	switch {
	case err == nil:
		return signInOK, nil
	case ctx.Err() != nil:
		return signInUnknown, ctx.Err()
	case refusedAt(1):
		return signInRefused, nil
	case rep.OnlySendingFailed() && refusedAt(2) && !acc.ReceiveOnly:
		return signInSendRefused, nil
	case rep.OnlySendingFailed():
		return signInReceives, nil
	}
	return signInUnknown, nil
}

// pairResult is what settle decided: push secrets to the synced accounts, take
// them here, or neither. theirs is how the synced ones did.
type pairResult struct {
	push, take bool
	secrets    vaultSecrets
	theirs     signInResult
	again      bool // nothing could be told: as if it had not looked
	seen       bool // the same pair as before: not asked again
	retry      bool // not settled for good
}

// pairOf names what settle looks at.
func (r *syncRound) pairOf(l localSyncAccount, have vaultEntry) string {
	return r.key.fingerprint([]any{l.secrets, have.Secrets, have.Refused, l.works})
}

// settle decides between two passwords for the same servers. It corrects l and
// the account's status by what the server says.
func (r *syncRound) settle(ctx context.Context, l *localSyncAccount, have vaultEntry, was syncSeen, known bool) (pairResult, error) {
	wait := time.UnixMilli(was.PairAt).Add(settleRetry).Sub(r.now)
	if was.Pair == r.pairOf(*l, have) && (was.PairAt == 0 || wait > 0 && wait <= settleRetry) { // else the clock was set back
		return pairResult{seen: true}, nil
	}
	ver := r.s.credentialVersion(l.id)
	mine, err := r.s.signInWith(ctx, l.id, l.secrets)
	if err != nil || mine == signInUnknown {
		return pairResult{again: true}, err
	}
	theirs, err := r.s.signInWith(ctx, l.id, have.Secrets)
	if err != nil {
		return pairResult{again: true}, err
	}
	if err := r.correct(ctx, l, mine, ver); err != nil {
		return pairResult{}, err
	}
	changed := known && was.Secrets != r.key.fingerprint(l.secrets) && have.SecretsAt <= was.SecretsAt
	return judge(mine, theirs, l.secrets, have.Secrets, changed), nil
}

// judge picks from two sign-ins' results. changed is whether the user changed
// this device's since it last synced.
func judge(mine, theirs signInResult, own, synced vaultSecrets, changed bool) pairResult {
	out := pairResult{theirs: theirs, secrets: own, retry: mine != signInOK || theirs == signInUnknown || theirs == signInReceives}
	switch {
	case theirs == signInUnknown:
	case mine == signInOK:
		out.push = theirs.refused() || theirs == signInOK && changed
		out.secrets = completed(own, synced, theirs)
	case theirs == signInOK:
		out.take, out.secrets, out.retry = true, synced, false
	case mine == signInRefused && theirs.receives(): // the main password alone; each keeps its sending one
		out.take, out.secrets.Main, out.secrets.OAuthClient = true, synced.Main, synced.OAuthClient
	case mine.receives() && theirs == signInRefused:
		out.push, out.secrets.Send = true, synced.Send
	}
	return out
}

func (s *Service) credentialVersion(id int64) uint64 {
	s.credMu.Lock()
	defer s.credMu.Unlock()
	return s.credVer[id]
}

// correct records how this device's own sign-in, of version ver, did.
func (r *syncRound) correct(ctx context.Context, l *localSyncAccount, mine signInResult, ver uint64) error {
	if mine == signInOK && !l.works || mine.receives() && !l.receives {
		if r.s.credentialVersion(l.id) != ver {
			return errSecretsChanged
		}
		if err := r.s.credentialsUpdated(ctx, l.id, nil); err != nil {
			return err
		}
		l.receives, l.works = true, true
		ver = r.s.credentialVersion(l.id)
	}
	switch {
	case mine == signInRefused && l.receives:
		l.receives, l.works = false, false
		return r.s.ifCurrent(l.id, ver, func() error { return r.s.setStatus(ctx, l.id, "reauth_required", "auth_rejected") })
	case mine == signInSendRefused && l.works:
		l.works = false
		return r.s.ifCurrent(l.id, ver, func() error {
			_, err := r.s.execAccount(ctx, l.id, "UPDATE accounts SET smtp_reauth = 1 WHERE id = ? AND smtp_reauth = 0", l.id)
			return err
		})
	}
	return nil
}

// restored is v with the entries this device's keychain lost: those it had
// when it last looked (was) and has no more.
func restored(v, from vaultSecrets, was syncSeen) vaultSecrets {
	v.Main = cmp.Or(v.Main, from.Main)
	if was.Send {
		v.Send = cmp.Or(v.Send, from.Send)
	}
	if was.Client {
		v.OAuthClient = cmp.Or(v.OAuthClient, from.OAuthClient)
	}
	return v
}

// completed is v for the other devices: with the entries they have and this
// one never needed, unless the sending server refused theirs.
func completed(v, theirs vaultSecrets, how signInResult) vaultSecrets {
	v.OAuthClient = cmp.Or(v.OAuthClient, theirs.OAuthClient)
	if how != signInSendRefused {
		v.Send = cmp.Or(v.Send, theirs.Send)
	}
	return v
}
