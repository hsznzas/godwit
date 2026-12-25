package core

import (
	"encoding/json"
	"fmt"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/zalando/go-keyring"
)

// syncDevice is a Godwit install; two of them share the process's fake
// keychain as two data directories do, each under its own install ID.
func syncDevice(t *testing.T) *Service {
	t.Helper()
	s, err := New(bg, Options{DataDir: t.TempDir()})
	require.NoError(t, err)
	t.Cleanup(func() { s.Close() })
	return s
}

type syncMailbox struct {
	im   *testmail.IMAP
	smtp string
	in   *testmail.Inbox
}

func (m syncMailbox) setPassword(pw string) {
	m.im.SetPassword(pw)
	m.in.SetPassword(pw)
}

func newSyncMailbox(t *testing.T, opts ...testmail.Option) syncMailbox {
	t.Helper()
	im := testmail.StartIMAP(t, opts...)
	smtp, in := testmail.StartSMTP(t, testmail.SaveToSent(im))
	return syncMailbox{im, smtp, in}
}

func (m syncMailbox) add(t *testing.T, s *Service, email string) Account {
	t.Helper()
	ih, ip := splitAddr(t, m.im.Addr)
	sh, sp := splitAddr(t, m.smtp)
	acc, err := s.AddAccount(bg, AccountInput{Email: email, Username: "alice", Password: "secret",
		Receiving: Server{Protocol: auth.IMAP, Host: ih, Port: ip, Security: SecurityNone},
		Sending:   Server{Protocol: auth.SMTP, Host: sh, Port: sp, Security: SecurityNone}})
	require.NoError(t, err)
	return acc
}

// vaultMessages are the raw messages in the vault folder.
func vaultMessages(t *testing.T, s *Service, id int64) map[backend.Location][]byte {
	t.Helper()
	v, release, err := s.dialVault(bg, id)
	require.NoError(t, err)
	defer release()
	raws, err := v.ReadVault(bg)
	require.NoError(t, err)
	return raws
}

func emails(accs []Account) (out []string) {
	for _, a := range accs {
		out = append(out, a.Email)
	}
	return out
}

func listEmails(t *testing.T, s *Service) []string {
	t.Helper()
	accs, err := s.ListAccounts(bg)
	require.NoError(t, err)
	return emails(accs)
}

func accountNamed(t *testing.T, s *Service, email string) Account {
	t.Helper()
	accs, err := s.ListAccounts(bg)
	require.NoError(t, err)
	for _, a := range accs {
		if a.Email == email {
			return a
		}
	}
	t.Fatalf("no account %s", email)
	return Account{}
}

func syncRoundOK(t *testing.T, s *Service) []Account {
	t.Helper()
	added, err := s.SyncAccounts(bg)
	require.NoError(t, err)
	return added
}

// The point of it: sign in to the main account on a second device, type the
// code, and the other accounts are there, signed in.
func TestAccountSyncSecondDevice(t *testing.T) {
	for name, opts := range map[string][]testmail.Option{"imap": nil, "gmail": {testmail.Gmail()}} {
		t.Run(name, func(t *testing.T) {
			keyring.MockInit()
			main, work := newSyncMailbox(t, opts...), newSyncMailbox(t)
			a, b := syncDevice(t), syncDevice(t)
			mainA := main.add(t, a, "main@example.com")
			work.add(t, a, "work@example.com")

			code, err := a.EnableAccountSync(bg, mainA.ID, false)
			require.NoError(t, err)
			raws := vaultMessages(t, a, mainA.ID)
			require.Len(t, raws, 1)
			for _, raw := range raws {
				assert.NotContains(t, string(raw), "work@example.com", "the mailbox sees only the box")
				for _, l := range strings.Split(string(raw), "\r\n") {
					assert.LessOrEqual(t, len(l), 998)
				}
			}

			mainB := main.add(t, b, "main@example.com")
			added, err := b.JoinAccountSync(bg, mainB.ID, strings.ToLower(strings.ReplaceAll(code, "-", " ")))
			require.NoError(t, err)
			assert.Equal(t, []string{"work@example.com"}, emails(added))
			workB := accountNamed(t, b, "work@example.com")
			assert.Equal(t, "ok", workB.Status)
			pw, err := keyring.Get(keyringService, b.keyringUser(workB.ID))
			require.NoError(t, err)
			assert.Equal(t, "secret", pw)
			require.NoError(t, b.SyncNow(bg, workB.ID), "it signs in")

			// Later changes travel both ways, and settle.
			third := newSyncMailbox(t)
			third.add(t, b, "third@example.com")
			syncRoundOK(t, b)
			assert.Equal(t, []string{"third@example.com"}, emails(syncRoundOK(t, a)))
			before := vaultMessages(t, a, mainA.ID)
			require.Len(t, before, 1, "older messages are removed")
			syncRoundOK(t, a)
			syncRoundOK(t, b)
			syncRoundOK(t, a)
			assert.Equal(t, before, vaultMessages(t, a, mainA.ID), "nothing changed, nothing written")

			if name == "gmail" { // which keeps what is only expunged from a label
				for _, box := range []string{testmail.GmailAllMail, testmail.GmailTrash} {
					st, err := main.im.User.Status(box, &imap.StatusOptions{NumMessages: true})
					require.NoError(t, err)
					assert.LessOrEqual(t, *st.NumMessages, uint32(1), "old copies are gone from %s", box)
				}
			}

			// Its folder is not a mail folder.
			require.NoError(t, a.SyncNow(bg, mainA.ID))
			folders, err := a.ListFolders(bg, mainA.ID)
			require.NoError(t, err)
			for _, f := range folders {
				assert.NotContains(t, f.Name, backend.VaultFolder)
			}
			rows, err := a.db.Query(bg, "SELECT count(*) FROM messages WHERE subject LIKE 'Godwit account sync%'")
			require.NoError(t, err)
			assert.EqualValues(t, 0, rows.Values[0][0], "not in All Mail either")
			st, err := a.AccountSyncStatus(bg)
			require.NoError(t, err)
			assert.True(t, st.On)
			assert.Equal(t, 3, st.Accounts)
			assert.Empty(t, st.Problem)
		})
	}
}

func TestAccountSyncPasswordChange(t *testing.T) {
	keyring.MockInit()
	main, work := newSyncMailbox(t), newSyncMailbox(t)
	a, b := syncDevice(t), syncDevice(t)
	mainA := main.add(t, a, "main@example.com")
	workA := work.add(t, a, "work@example.com")
	code, err := a.EnableAccountSync(bg, mainA.ID, false)
	require.NoError(t, err)
	_, err = b.JoinAccountSync(bg, main.add(t, b, "main@example.com").ID, code)
	require.NoError(t, err)

	work.setPassword("changed")
	workB := accountNamed(t, b, "work@example.com")
	require.Error(t, b.SyncNow(bg, workB.ID))
	assert.Equal(t, "reauth_required", accountNamed(t, b, "work@example.com").Status)
	syncRoundOK(t, b)
	// A device's refused password must not replace a good one.
	require.NoError(t, keyring.Set(keyringService, a.keyringUser(workA.ID), "changed"))
	syncRoundOK(t, a)
	syncRoundOK(t, b)
	require.NoError(t, b.SyncNow(bg, workB.ID))
	assert.Equal(t, "ok", accountNamed(t, b, "work@example.com").Status)
	pw, _ := keyring.Get(keyringService, a.keyringUser(workA.ID))
	assert.Equal(t, "changed", pw)
}

// Removing an account on one device takes it out of the synced accounts and
// no further: other devices keep theirs, new ones do not get it.
func TestAccountSyncRemoval(t *testing.T) {
	keyring.MockInit()
	main, work := newSyncMailbox(t), newSyncMailbox(t)
	a, b, c := syncDevice(t), syncDevice(t), syncDevice(t)
	mainA := main.add(t, a, "main@example.com")
	workA := work.add(t, a, "work@example.com")
	code, err := a.EnableAccountSync(bg, mainA.ID, false)
	require.NoError(t, err)
	_, err = b.JoinAccountSync(bg, main.add(t, b, "main@example.com").ID, code)
	require.NoError(t, err)

	require.NoError(t, a.RemoveAccount(bg, workA.ID))
	assert.Empty(t, syncRoundOK(t, a), "it does not come back")
	syncRoundOK(t, b)
	syncRoundOK(t, a)
	assert.Equal(t, []string{"main@example.com"}, listEmails(t, a))
	assert.Contains(t, listEmails(t, b), "work@example.com")
	added, err := c.JoinAccountSync(bg, main.add(t, c, "main@example.com").ID, code)
	require.NoError(t, err)
	assert.Empty(t, added)

	work.add(t, a, "work@example.com") // added again: shared again
	syncRoundOK(t, a)
	assert.Equal(t, []string{"work@example.com"}, emails(syncRoundOK(t, c)))
}

func TestAccountSyncCodes(t *testing.T) {
	keyring.MockInit()
	main := newSyncMailbox(t)
	a, b := syncDevice(t), syncDevice(t)
	mainA, mainB := main.add(t, a, "main@example.com"), main.add(t, b, "main@example.com")

	_, err := b.JoinAccountSync(bg, mainB.ID, newSyncCode())
	require.ErrorIs(t, err, ErrAccountSyncNone)
	code, err := a.EnableAccountSync(bg, mainA.ID, false)
	require.NoError(t, err)
	shown, err := a.AccountSyncCode(bg)
	require.NoError(t, err)
	assert.Equal(t, code, shown)

	for _, bad := range []string{"", "hello", newSyncCode()} {
		_, err = b.JoinAccountSync(bg, mainB.ID, bad)
		require.ErrorIs(t, err, ErrAccountSyncCode, "%q", bad)
	}
	st, err := b.AccountSyncStatus(bg)
	require.NoError(t, err)
	assert.False(t, st.On, "a refused code leaves it off")
	_, err = b.EnableAccountSync(bg, mainB.ID, false)
	require.ErrorIs(t, err, ErrAccountSyncExists)
	require.Len(t, vaultMessages(t, a, mainA.ID), 1)

	// Starting over: the old code opens nothing, and the first device says so.
	_, err = b.EnableAccountSync(bg, mainB.ID, true)
	require.NoError(t, err)
	require.Len(t, vaultMessages(t, b, mainB.ID), 1)
	_, err = a.SyncAccounts(bg)
	require.ErrorIs(t, err, ErrAccountSyncCode)
	st, err = a.AccountSyncStatus(bg)
	require.NoError(t, err)
	assert.Equal(t, "code", st.Problem)

	require.NoError(t, b.DisableAccountSync(bg, true))
	assert.Empty(t, vaultMessages(t, b, mainB.ID))
	_, err = b.AccountSyncCode(bg)
	require.ErrorIs(t, err, ErrAccountSyncOff)
	_, err = keyring.Get(keyringService, b.accountSyncUser())
	require.ErrorIs(t, err, keyring.ErrNotFound)
}

// Mail someone else puts in the folder is neither read as accounts nor deleted.
func TestAccountSyncForeignMail(t *testing.T) {
	keyring.MockInit()
	main := newSyncMailbox(t)
	a := syncDevice(t)
	mainA := main.add(t, a, "main@example.com")
	_, err := a.EnableAccountSync(bg, mainA.ID, false)
	require.NoError(t, err)
	raw := "From: x@example.com\r\nSubject: hi\r\n\r\nhello\r\n"
	_, err = main.im.User.Append(backend.VaultFolder, literal(raw), &imap.AppendOptions{})
	require.NoError(t, err)
	newSyncMailbox(t).add(t, a, "work@example.com")
	syncRoundOK(t, a)
	raws := vaultMessages(t, a, mainA.ID)
	require.Len(t, raws, 2)
	require.NoError(t, a.DisableAccountSync(bg, true))
	raws = vaultMessages(t, a, mainA.ID)
	require.Len(t, raws, 1)
	for _, r := range raws {
		assert.Contains(t, string(r), "hello")
	}
}

func TestVaultSealing(t *testing.T) {
	_, key, err := parseSyncCode(newSyncCode())
	require.NoError(t, err)
	doc := vaultDoc{Version: vaultDocVersion, Accounts: map[string]vaultEntry{"w@example.com": {Secrets: vaultSecrets{Main: "hunter2hunter2"}, At: 1}}}
	raw, err := sealVault(key, "Main@example.com", doc, time.Now())
	require.NoError(t, err)
	got, err := openVault(key, "main@example.com", raw)
	require.NoError(t, err)
	assert.Equal(t, doc.Accounts, got.Accounts)
	_, err = openVault(key, "other@example.com", raw)
	require.ErrorIs(t, err, ErrAccountSyncCode, "bound to its mailbox")
	i := len(raw) - 30
	changed := append([]byte(nil), raw...)
	if changed[i]++; raw[i] == 'Z' || raw[i] == 'z' || raw[i] == '9' || raw[i] == '+' || raw[i] == '/' {
		changed[i] = 'A'
	}
	_, err = openVault(key, "main@example.com", changed)
	require.Error(t, err)
}

func TestMergeVaults(t *testing.T) {
	e := func(at int64) vaultEntry { return vaultEntry{At: at} }
	got := mergeVaults([]vaultDoc{
		{Accounts: map[string]vaultEntry{"a": e(1), "b": e(5), "c": e(1)}},
		{Accounts: map[string]vaultEntry{"a": e(3), "d": e(2)}, Removed: map[string]int64{"b": 4, "c": 2}},
	})
	assert.Equal(t, map[string]vaultEntry{"a": e(3), "b": e(5), "d": e(2)}, got.Accounts)
	assert.Equal(t, map[string]int64{"c": 2}, got.Removed)
}

// A working OAuth sign-in is never replaced, and does not write a new message
// each time the provider rotates its token; a renewed one is shared.
func TestSyncDirectionOAuth(t *testing.T) {
	_, key, _ := parseSyncCode(newSyncCode())
	now := time.Now()
	cfg := ExportedAccount{Receiving: ExportedServer{Host: "h", Auth: AuthOAuth}}
	l := localSyncAccount{config: cfg, secrets: vaultSecrets{Main: "mine"}, receives: true, works: true}
	v := vaultEntry{Config: cfg, Secrets: vaultSecrets{Main: "theirs"}, SecretsAt: now.UnixMilli()}
	servers := key.fingerprint(serversOf(cfg))
	was := syncSeen{Tried: "older", Servers: servers}
	check := func(l localSyncAccount, v vaultEntry, was syncSeen, push, take bool) {
		t.Helper()
		p, k := syncDirection(key, l, v, true, was, true, now)
		assert.Equal(t, [2]bool{push, take}, [2]bool{p, k})
	}
	check(l, v, was, false, false)
	check(l, v, syncSeen{Broken: true, Servers: servers}, true, false)
	old := v
	old.SecretsAt = now.Add(-8 * 24 * time.Hour).UnixMilli()
	check(l, old, was, true, false)
	broken := l
	broken.works, broken.receives = false, false
	check(broken, v, was, false, true)
	check(broken, v, syncSeen{Tried: key.fingerprint(v.Secrets)}, false, false) // tried already
	sending := l                                                                // only the sending server refuses it
	sending.works = false
	check(sending, v, was, false, false)
	refused := v
	refused.Refused = true
	check(l, refused, was, false, false) // or two devices trade rotated tokens for ever
	moved := old
	moved.Config.Receiving.Host = "elsewhere"
	check(broken, moved, was, false, false)
	check(l, moved, syncSeen{Broken: true, Servers: servers}, false, false) // else two devices replace each other's forever
}

type syncPair struct {
	main, work   syncMailbox
	a, b         *Service
	mainA, workA Account
	code         string
}

// newSyncPair is device A with two accounts and sync on, and B with none yet.
func newSyncPair(t *testing.T) syncPair {
	t.Helper()
	keyring.MockInit()
	p := syncPair{main: newSyncMailbox(t), work: newSyncMailbox(t), a: syncDevice(t), b: syncDevice(t)}
	p.mainA, p.workA = p.main.add(t, p.a, "main@example.com"), p.work.add(t, p.a, "work@example.com")
	var err error
	p.code, err = p.a.EnableAccountSync(bg, p.mainA.ID, false)
	require.NoError(t, err)
	return p
}

func (p syncPair) join(t *testing.T) {
	t.Helper()
	_, err := p.b.JoinAccountSync(bg, p.main.add(t, p.b, "main@example.com").ID, p.code)
	require.NoError(t, err)
}

func workPassword(t *testing.T, s *Service) string {
	t.Helper()
	pw, err := keyring.Get(keyringService, s.keyringUser(accountNamed(t, s, "work@example.com").ID))
	require.NoError(t, err)
	return pw
}

// A device that joins with an outdated password it has not yet been refused
// must not spread it, and takes the good one.
func TestAccountSyncJoinStalePassword(t *testing.T) {
	p := newSyncPair(t)
	workB := p.work.add(t, p.b, "work@example.com")
	p.work.setPassword("changed")
	require.NoError(t, keyring.Set(keyringService, p.a.keyringUser(p.workA.ID), "changed"))
	syncRoundOK(t, p.a)
	p.join(t)
	syncRoundOK(t, p.a)
	assert.Equal(t, "changed", workPassword(t, p.a))
	assert.Equal(t, "changed", workPassword(t, p.b))
	require.NoError(t, p.b.SyncNow(bg, workB.ID))
}

// Erasing the synced copy holds: another device says so and does not bring it back.
func TestAccountSyncErased(t *testing.T) {
	p := newSyncPair(t)
	p.join(t)
	require.NoError(t, p.a.DisableAccountSync(bg, true))
	_, err := p.b.SyncAccounts(bg)
	require.ErrorIs(t, err, ErrAccountSyncNone)
	assert.Empty(t, vaultMessages(t, p.a, p.mainA.ID))
	st, err := p.b.AccountSyncStatus(bg)
	require.NoError(t, err)
	assert.Equal(t, "none", st.Problem)
}

// Whoever controls the mailbox can put an old message back; it must not bring
// an old password back.
func TestAccountSyncReplay(t *testing.T) {
	p := newSyncPair(t)
	var old []byte
	for _, raw := range vaultMessages(t, p.a, p.mainA.ID) {
		old = raw
	}
	p.work.setPassword("changed")
	require.NoError(t, keyring.Set(keyringService, p.a.keyringUser(p.workA.ID), "changed"))
	syncRoundOK(t, p.a)
	v, release, err := p.a.dialVault(bg, p.mainA.ID)
	require.NoError(t, err)
	defer release()
	require.NoError(t, v.RemoveVault(bg, slices.Collect(maps.Keys(vaultMessages(t, p.a, p.mainA.ID)))))
	require.NoError(t, v.WriteVault(bg, old))
	syncRoundOK(t, p.a)
	assert.Equal(t, "changed", workPassword(t, p.a))
	p.join(t)
	assert.Equal(t, "changed", workPassword(t, p.b), "the synced copy is put right too")
}

// Nor does an old message bring back an account this device removed.
func TestAccountSyncReplayRemoved(t *testing.T) {
	p := newSyncPair(t)
	var old []byte
	for _, raw := range vaultMessages(t, p.a, p.mainA.ID) {
		old = raw
	}
	require.NoError(t, p.a.RemoveAccount(bg, p.workA.ID))
	syncRoundOK(t, p.a)
	v, release, err := p.a.dialVault(bg, p.mainA.ID)
	require.NoError(t, err)
	defer release()
	require.NoError(t, v.RemoveVault(bg, slices.Collect(maps.Keys(vaultMessages(t, p.a, p.mainA.ID)))))
	require.NoError(t, v.WriteVault(bg, old))
	assert.Empty(t, syncRoundOK(t, p.a))
}

// A lost sending password comes back, and its loss does not spread.
func TestAccountSyncLostSendPassword(t *testing.T) {
	p := newSyncPair(t)
	p.work.in.SetPassword("send")
	require.NoError(t, p.a.UpdateSendPassword(bg, p.workA.ID, "send"))
	syncRoundOK(t, p.a)
	p.join(t)
	workB := accountNamed(t, p.b, "work@example.com")
	require.NoError(t, keyring.Delete(keyringService, p.a.sendUser(p.workA.ID)))
	syncRoundOK(t, p.a)
	syncRoundOK(t, p.b)
	for _, user := range []string{p.a.sendUser(p.workA.ID), p.b.sendUser(workB.ID)} {
		got, err := keyring.Get(keyringService, user)
		require.NoError(t, err)
		assert.Equal(t, "send", got)
	}
}

// Three devices, one joining late with whatever password it has; passwords
// changed at the server and typed in anywhere, the server refusing a good one
// now and then, in any order. Once all have looked again, each has the password
// that works, and nobody writes any more.
func TestAccountSyncConverges(t *testing.T) {
	for seed := range uint64(20) {
		t.Run(fmt.Sprint(seed), func(t *testing.T) { convergeOnce(t, rand.New(rand.NewPCG(seed, 1))) })
	}
}

func convergeOnce(t *testing.T, rnd *rand.Rand) {
	p := newSyncPair(t)
	p.join(t)
	c := syncDevice(t)
	mainC := p.main.add(t, c, "main@example.com")
	p.work.add(t, c, "work@example.com")
	devices, joined, good := []*Service{p.a, p.b, c}, false, "secret"
	id := func(s *Service) int64 { return accountNamed(t, s, "work@example.com").ID }
	round := func(d int) {
		if d == 2 && !joined {
			joined = true
			_, err := c.JoinAccountSync(bg, mainC.ID, p.code)
			require.NoError(t, err)
			return
		}
		syncRoundOK(t, devices[d])
	}
	var log []string
	for i := range 14 {
		d := rnd.IntN(len(devices))
		s, did := devices[d], "syncs"
		switch rnd.IntN(6) {
		case 0:
			good, did = fmt.Sprintf("p%d", i), "types a new password"
			p.work.setPassword(good)
			require.NoError(t, s.UpdatePassword(bg, id(s), good))
		case 1:
			did = "is refused for a moment"
			p.work.setPassword("nobody has this")
			_ = s.SyncNow(bg, id(s))
			p.work.setPassword(good)
		case 2, 3:
			did = "connects"
			_ = s.SyncNow(bg, id(s))
		default:
			round(d)
		}
		log = append(log, fmt.Sprint(d, " ", did))
	}
	settle := func() {
		for d, s := range devices {
			_ = s.SyncNow(bg, id(s))
			round(d)
		}
	}
	for range 5 {
		settle()
	}
	for d, s := range devices {
		assert.Equal(t, good, workPassword(t, s), "device %d after %v", d, log)
		require.NoError(t, s.SyncNow(bg, id(s)))
	}
	before := vaultMessages(t, p.a, p.mainA.ID)
	settle()
	assert.Equal(t, before, vaultMessages(t, p.a, p.mainA.ID), "settled")
}

// A good password refused for a moment does not give way to an outdated one
// that merely has not been refused yet.
func TestAccountSyncMomentaryRefusal(t *testing.T) {
	p := newSyncPair(t)
	p.work.add(t, p.b, "work@example.com") // with the password about to be outdated
	p.work.setPassword("changed")
	require.NoError(t, p.a.UpdatePassword(bg, p.workA.ID, "changed"))
	syncRoundOK(t, p.a)
	p.work.setPassword("nobody has this")
	require.Error(t, p.a.SyncNow(bg, p.workA.ID))
	syncRoundOK(t, p.a)
	p.work.setPassword("changed")
	require.NoError(t, p.a.SyncNow(bg, p.workA.ID))

	p.join(t)
	syncRoundOK(t, p.a)
	assert.Equal(t, "changed", workPassword(t, p.a))
	assert.Equal(t, "changed", workPassword(t, p.b))
}

// A device that signs in to both servers with one password is not given
// another's separate sending password.
func TestAccountSyncNoSendPasswordNeeded(t *testing.T) {
	p := newSyncPair(t)
	p.work.in.AddPassword("send")
	require.NoError(t, p.a.UpdateSendPassword(bg, p.workA.ID, "send"))
	syncRoundOK(t, p.a)
	workB := p.work.add(t, p.b, "work@example.com")
	p.join(t)
	_, err := keyring.Get(keyringService, p.b.sendUser(workB.ID))
	require.ErrorIs(t, err, keyring.ErrNotFound)

	p.work.setPassword("changed") // nor does its lack of one remove the other's
	require.NoError(t, p.b.UpdatePassword(bg, workB.ID, "changed"))
	syncRoundOK(t, p.b)
	syncRoundOK(t, p.a)
	assert.Equal(t, "changed", workPassword(t, p.a))
	got, err := keyring.Get(keyringService, p.a.sendUser(p.workA.ID))
	require.NoError(t, err)
	assert.Equal(t, "send", got)
}

// An account imported again under the same address with another server has no
// sign-in: the synced password must not be paired with that server.
func TestAccountSyncOtherServer(t *testing.T) {
	p := newSyncPair(t)
	data, err := p.a.ExportAccounts(bg)
	require.NoError(t, err)
	require.NoError(t, p.a.RemoveAccount(bg, p.workA.ID))
	var ex AccountExport
	require.NoError(t, json.Unmarshal(data, &ex))
	ex.Accounts = slices.DeleteFunc(ex.Accounts, func(e ExportedAccount) bool { return e.Email != "work@example.com" })
	good := ex.Accounts[0].Receiving.Port
	_, ex.Accounts[0].Receiving.Port = splitAddr(t, newSyncMailbox(t).im.Addr)
	data, err = json.Marshal(ex)
	require.NoError(t, err)
	_, err = p.a.ImportAccounts(bg, data)
	require.NoError(t, err)
	syncRoundOK(t, p.a)
	p.join(t)
	assert.Equal(t, good, accountNamed(t, p.b, "work@example.com").Receiving.Port)
}

func movedTo(t *testing.T, s *Service, m syncMailbox) {
	t.Helper()
	acc := accountNamed(t, s, "work@example.com")
	recv := acc.Receiving
	_, recv.Port = splitAddr(t, m.im.Addr)
	_, err := s.UpdateAccount(bg, acc.ID, AccountPatch{Servers: &ServerSettings{Username: acc.Username, Receiving: recv, Sending: acc.Sending}})
	require.NoError(t, err)
}

// A password changed on both devices since they last synced: neither replaces
// the other, and the one the server refuses gives way.
func TestAccountSyncBothChanged(t *testing.T) {
	p := newSyncPair(t)
	p.join(t)
	workB := accountNamed(t, p.b, "work@example.com")
	require.NoError(t, keyring.Set(keyringService, p.a.keyringUser(p.workA.ID), "p2")) // never uploaded
	p.work.setPassword("p3")
	require.NoError(t, keyring.Set(keyringService, p.b.keyringUser(workB.ID), "p3"))
	syncRoundOK(t, p.b)
	syncRoundOK(t, p.a) // whose status does not say yet that p2 is refused
	syncRoundOK(t, p.b)
	assert.Equal(t, "p3", workPassword(t, p.b))
	assert.Equal(t, "p3", workPassword(t, p.a))
	require.NoError(t, p.a.SyncNow(bg, p.workA.ID))
}

// While the server cannot be asked, neither password replaces the other, and
// a pair it has judged is not tried again every round.
func TestAccountSyncSettle(t *testing.T) {
	p := newSyncPair(t)
	p.join(t)
	workB := accountNamed(t, p.b, "work@example.com")
	p.work.setPassword("changed")
	require.NoError(t, p.a.UpdatePassword(bg, p.workA.ID, "changed"))
	syncRoundOK(t, p.a)
	p.work.setPassword("nobody has this")
	require.NoError(t, keyring.Set(keyringService, p.b.keyringUser(workB.ID), "p4"))
	syncRoundOK(t, p.b)
	assert.Equal(t, "p4", workPassword(t, p.b))
	n := p.work.im.Logins()
	syncRoundOK(t, p.b) // its status changed: once more
	syncRoundOK(t, p.b)
	syncRoundOK(t, p.b)
	assert.LessOrEqual(t, p.work.im.Logins()-n, int64(4))
	p.work.setPassword("changed")
	require.NoError(t, keyring.Set(keyringService, p.b.keyringUser(workB.ID), "p5"))
	syncRoundOK(t, p.b)
	assert.Equal(t, "changed", workPassword(t, p.b))
	syncRoundOK(t, p.a)
	assert.Equal(t, "changed", workPassword(t, p.a))
}

// Renaming an account on a device with its old server leaves the synced server alone.
func TestAccountSyncServerEditSurvivesRename(t *testing.T) {
	p := newSyncPair(t)
	p.join(t)
	moved := newSyncMailbox(t)
	movedTo(t, p.a, moved)
	syncRoundOK(t, p.a)
	name := "Office"
	_, err := p.b.UpdateAccount(bg, accountNamed(t, p.b, "work@example.com").ID, AccountPatch{Name: &name})
	require.NoError(t, err)
	syncRoundOK(t, p.b)
	c := syncDevice(t)
	_, err = c.JoinAccountSync(bg, p.main.add(t, c, "main@example.com").ID, p.code)
	require.NoError(t, err)
	got := accountNamed(t, c, "work@example.com")
	_, port := splitAddr(t, moved.im.Addr)
	assert.Equal(t, port, got.Receiving.Port)
	assert.Equal(t, name, got.Name)
}

// A device that joins with an account another one removed keeps it to itself.
func TestAccountSyncJoinKeepsRemoval(t *testing.T) {
	p := newSyncPair(t)
	require.NoError(t, p.a.RemoveAccount(bg, p.workA.ID))
	syncRoundOK(t, p.a)
	p.work.add(t, p.b, "work@example.com")
	p.join(t)
	syncRoundOK(t, p.b)
	assert.Empty(t, syncRoundOK(t, p.a))
	assert.Contains(t, listEmails(t, p.b), "work@example.com")

	require.NoError(t, p.b.DisableAccountSync(bg, false)) // and again after leaving
	_, err := p.b.JoinAccountSync(bg, accountNamed(t, p.b, "main@example.com").ID, p.code)
	require.NoError(t, err)
	assert.Empty(t, syncRoundOK(t, p.a))
}

// A sign-in missing from the keychain comes back.
func TestAccountSyncLostKeychainEntry(t *testing.T) {
	p := newSyncPair(t)
	require.NoError(t, keyring.Delete(keyringService, p.a.keyringUser(p.workA.ID)))
	syncRoundOK(t, p.a)
	assert.Equal(t, "secret", workPassword(t, p.a))
}

// A server that will not delete old messages does not fill up.
func TestAccountSyncRemovalRefused(t *testing.T) {
	keyring.MockInit()
	main, a := newSyncMailbox(t, testmail.Gmail()), syncDevice(t)
	mainA := main.add(t, a, "main@example.com")
	_, err := a.EnableAccountSync(bg, mainA.ID, false)
	require.NoError(t, err)
	require.NoError(t, main.im.User.Delete(testmail.GmailTrash))
	newSyncMailbox(t).add(t, a, "work@example.com")
	for range 4 {
		syncRoundOK(t, a)
	}
	assert.Len(t, vaultMessages(t, a, mainA.ID), 2)
}

// When turning it on fails after the message is stored, the message goes too:
// nobody was shown its code.
func TestAccountSyncEnableCutOff(t *testing.T) {
	keyring.MockInit()
	main, a := newSyncMailbox(t), syncDevice(t)
	mainA := main.add(t, a, "main@example.com")
	main.im.DropAfterNextAppend()
	_, err := a.EnableAccountSync(bg, mainA.ID, false)
	if err != nil {
		assert.Empty(t, vaultMessages(t, a, mainA.ID))
		_, err = a.EnableAccountSync(bg, mainA.ID, false)
	}
	require.NoError(t, err)
	assert.Len(t, vaultMessages(t, a, mainA.ID), 1)
}

func TestAccountSyncNeedsUIDPlus(t *testing.T) {
	keyring.MockInit()
	a := syncDevice(t)
	acc := newSyncMailbox(t, testmail.WithoutUIDPlus()).add(t, a, "main@example.com")
	_, err := a.EnableAccountSync(bg, acc.ID, false)
	require.ErrorIs(t, err, ErrAccountSyncUnsupported)
}

func TestMergeVaultEntries(t *testing.T) {
	pw := func(p string, at, secretsAt int64, host string) vaultDoc {
		return vaultDoc{Accounts: map[string]vaultEntry{"w": {Config: ExportedAccount{Name: p, Receiving: ExportedServer{Host: host}},
			Secrets: vaultSecrets{Main: p}, At: at, SecretsAt: secretsAt}}}
	}
	got := mergeVaults([]vaultDoc{pw("new", 10, 10, "h"), pw("old", 11, 1, "h")}).Accounts["w"]
	assert.Equal(t, "new", got.Secrets.Main, "a later rename does not bring the old password back")
	assert.Equal(t, "old", got.Config.Name)
	got = mergeVaults([]vaultDoc{pw("new", 10, 10, "h"), pw("old", 11, 1, "other")}).Accounts["w"]
	assert.Equal(t, "old", got.Secrets.Main, "a password stays with its server")
	assert.Equal(t, "other", got.Config.Receiving.Host)
}

type literalString struct{ *strings.Reader }

func (l literalString) Size() int64 { return int64(l.Len()) }

func literal(s string) literalString { return literalString{strings.NewReader(s)} }
