package core

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

func TestJudge(t *testing.T) {
	own, synced := vaultSecrets{Main: "own", Send: "own send"}, vaultSecrets{Main: "synced", Send: "synced send"}
	for _, c := range []struct {
		mine, theirs      signInResult
		changed           bool
		push, take, retry bool
		main, send        string
	}{
		{signInOK, signInOK, false, false, false, false, "own", "own send"},
		{signInOK, signInOK, true, true, false, false, "own", "own send"},
		{signInOK, signInRefused, false, true, false, false, "own", "own send"},
		{signInOK, signInSendRefused, false, true, false, false, "own", "own send"},
		{signInOK, signInReceives, true, false, false, true, "own", "own send"},
		{signInOK, signInUnknown, true, false, false, true, "own", "own send"},
		{signInRefused, signInUnknown, false, false, false, true, "own", "own send"},
		{signInRefused, signInOK, false, false, true, false, "synced", "synced send"},
		{signInSendRefused, signInOK, false, false, true, false, "synced", "synced send"},
		{signInRefused, signInSendRefused, false, false, true, true, "synced", "own send"},
		{signInRefused, signInReceives, false, false, true, true, "synced", "own send"},
		{signInReceives, signInRefused, false, true, false, true, "own", "synced send"},
		{signInSendRefused, signInRefused, false, true, false, true, "own", "synced send"},
		{signInSendRefused, signInSendRefused, true, false, false, true, "own", "own send"},
		{signInRefused, signInRefused, true, false, false, true, "own", "own send"},
	} {
		got := judge(c.mine, c.theirs, own, synced, c.changed)
		assert.Equal(t, pairResult{push: c.push, take: c.take, retry: c.retry, theirs: c.theirs, secrets: vaultSecrets{Main: c.main, Send: c.send}}, got, "%+v", c)
	}
}

// roundAfter runs a round on s as if d had passed since its last.
func roundAfter(t *testing.T, s *Service, d time.Duration) {
	t.Helper()
	st, _, err := s.loadAccountSync(bg)
	require.NoError(t, err)
	for email, seen := range st.Seen {
		if seen.PairAt != 0 {
			seen.PairAt -= d.Milliseconds()
			st.Seen[email] = seen
		}
	}
	require.NoError(t, s.saveAccountSync(bg, st))
	syncRoundOK(t, s)
}

// A server that refuses both passwords for a moment is asked again later.
func TestAccountSyncBothRefused(t *testing.T) {
	p := newSyncPair(t)
	p.join(t)
	p.work.setPassword("changed")
	require.NoError(t, p.a.UpdatePassword(bg, p.workA.ID, "changed"))
	syncRoundOK(t, p.a)
	p.work.setPassword("nobody has this")
	syncRoundOK(t, p.b)
	p.work.setPassword("changed")
	syncRoundOK(t, p.b)
	assert.Equal(t, "secret", workPassword(t, p.b), "not yet")
	roundAfter(t, p.b, settleRetry)
	assert.Equal(t, "changed", workPassword(t, p.b))
}

// Trouble with the sending server does not keep the good main password away.
func TestAccountSyncSendingTrouble(t *testing.T) {
	p := newSyncPair(t)
	p.join(t)
	p.work.setPassword("changed")
	require.NoError(t, p.a.UpdatePassword(bg, p.workA.ID, "changed"))
	syncRoundOK(t, p.a)
	p.work.in.RejectAuth(true)
	syncRoundOK(t, p.b)
	assert.Equal(t, "changed", workPassword(t, p.b))
}

// Two outdated sending passwords are not tried every round.
func TestAccountSyncSendRefusedTwice(t *testing.T) {
	p := newSyncPair(t)
	p.join(t)
	workB := accountNamed(t, p.b, "work@example.com")
	require.NoError(t, keyring.Set(keyringService, p.b.sendUser(workB.ID), "outdated"))
	p.work.in.RejectAuth(true)
	syncRoundOK(t, p.b)
	n := p.work.im.Logins()
	for range 4 {
		syncRoundOK(t, p.b)
	}
	assert.Equal(t, n, p.work.im.Logins())
	assert.Equal(t, "reauth_required", accountNamed(t, p.b, "work@example.com").Status)
}
