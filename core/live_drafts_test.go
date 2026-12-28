package core

import (
	"context"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const shownInRole = `SELECT count(*) FROM messages m JOIN message_locations l ON l.message_id = m.id JOIN folders f ON f.id = l.folder_id
	WHERE m.message_id = ? AND f.role = ? AND l.shown`

// shows counts the folders of role that message mid shows in.
func (e *syncEnv) shows(t *testing.T, mid, role string) int {
	t.Helper()
	return e.count(t, shownInRole, mid, role)
}

// Mail sent and drafts written elsewhere reach Godwit as new mail does: pushed,
// not at the next round of every folder minutes later.
func TestWorkerPushesSentAndDrafts(t *testing.T) {
	for _, tc := range []struct {
		name         string
		opts         []testmail.Option
		sent, drafts string
	}{
		{"gmail", []testmail.Option{testmail.Gmail()}, testmail.GmailSent, testmail.GmailDrafts},
		{"imap", nil, "Sent", ""}, // its test server has no Drafts
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, _ := newWorkerEnv(t, tc.opts...)
			add := func(folder, mid string) {
				if len(tc.opts) > 0 {
					e.im.AddGmail(msg(mid), nil, folder, testmail.GmailAllMail)
				} else {
					e.put(t, folder, msg(mid))
				}
			}
			add(tc.sent, "sent@x")
			require.Eventually(t, func() bool { return e.shows(t, "sent@x", "sent") == 1 }, 5*time.Second, 10*time.Millisecond)
			if tc.drafts == "" {
				return
			}
			add(tc.drafts, "draft@x")
			require.Eventually(t, func() bool { return e.shows(t, "draft@x", "drafts") == 1 }, 5*time.Second, 10*time.Millisecond)
		})
	}
}

// They are pushed while the window is behind another app too, whose rounds
// cover the inbox alone.
func TestWorkerPushesDraftsInTheBackground(t *testing.T) {
	e, _ := newWorkerEnv(t, testmail.Gmail())
	e.s.SetInboxOnly(true)
	e.im.AddGmail(msg("draft@x"), nil, testmail.GmailDrafts, testmail.GmailAllMail)
	require.Eventually(t, func() bool { return e.shows(t, "draft@x", "drafts") == 1 }, 5*time.Second, 10*time.Millisecond)
}

// A draft is never stored, even for a moment, as mail that is only in All
// Mail: there it would look like mail the user sent.
func TestGmailDraftArrivesAsADraft(t *testing.T) {
	e := newSyncEnv(t, testmail.Gmail())
	e.sync(t)
	e.im.AddGmail(msg("draft@x"), nil, testmail.GmailDrafts, testmail.GmailAllMail)
	var seen []int
	setFor(t, &mailsync.BeforeFlagsWrite, func() { // between folders
		if e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'draft@x'") == 1 {
			seen = append(seen, e.shows(t, "draft@x", "drafts"))
		}
	})
	e.sync(t)
	require.NotEmpty(t, seen)
	assert.NotContains(t, seen, 0)
	assert.Equal(t, 1, e.shows(t, "draft@x", "drafts"))
}

// An edit in Gmail stores a new message and drops the old one. A round of
// Drafts and Sent alone sees it leave Drafts, not yet All Mail: until a round
// of every folder settles it, it shows nowhere.
func TestReplacedGmailDraftLeavesAtOnce(t *testing.T) {
	e := newSyncEnv(t, testmail.Gmail())
	m := e.im.AddGmail(msg("old@x"), nil, testmail.GmailDrafts, testmail.GmailAllMail)
	kept := e.im.AddGmail(msg("kept@x"), nil, testmail.GmailDrafts, testmail.GmailAllMail)
	e.sync(t)
	require.Equal(t, 1, e.shows(t, "old@x", "drafts"))
	m.Unlabel(testmail.GmailDrafts)
	m.Unlabel(testmail.GmailAllMail)
	kept.Unlabel(testmail.GmailDrafts) // still in All Mail: a full round shows it there again
	own := []backend.FolderRef{testmail.GmailSent, testmail.GmailDrafts}
	require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, own))
	assert.Zero(t, e.shows(t, "old@x", "drafts"))
	assert.Zero(t, e.shows(t, "old@x", "all"), "a draft gone from Drafts must not look like sent mail")
	e.sync(t)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'old@x'"))
	assert.Equal(t, 1, e.shows(t, "kept@x", "all"))
}

// A draft opens for editing without the server: its original was read ahead,
// and neither a sync under way nor a lost connection is waited for.
func TestServerDraftOpensOffline(t *testing.T) {
	for _, gmail := range []bool{false, true} {
		t.Run(fmt.Sprintf("gmail %v", gmail), func(t *testing.T) { opensOffline(t, gmail) })
	}
}

func opensOffline(t *testing.T, gmail bool) {
	raw := eml("their@x", "alice@example.com", "bob@example.com", "Plan", day, "written elsewhere")
	var e *sendEnv
	if gmail {
		e = newSendEnv(t, false, testmail.Gmail())
		e.im.AddGmail(raw, nil, testmail.GmailDrafts, testmail.GmailAllMail)
	} else {
		e = newServerDraftsEnv(t, false)
		e.put(t, "Drafts", raw)
	}
	e.sync(t)
	logins := e.im.Logins()
	unlock, err := e.s.lockAccount(bg, e.acc.ID) // a sync that takes long
	require.NoError(t, err)
	defer unlock()
	ctx, cancel := context.WithTimeout(bg, 2*time.Second)
	defer cancel()
	id, err := e.s.OpenServerDraft(ctx, e.idOf(t, "their@x"))
	require.NoError(t, err)
	d, err := e.s.GetDraft(bg, id)
	require.NoError(t, err)
	assert.Contains(t, d.HTML, "written elsewhere")
	assert.Equal(t, logins, e.im.Logins())
}

func (e *sendEnv) originals(t *testing.T) int {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(e.s.originalsDir(e.acc.ID), "*"))
	require.NoError(t, err)
	return len(files)
}

// Originals are kept across a restart, and no longer than their drafts.
func TestDraftOriginalsFollowDrafts(t *testing.T) {
	e := newServerDraftsEnv(t, false)
	e.put(t, "Drafts", eml("their@x", "alice@example.com", "bob@example.com", "Plan", day, "written elsewhere"))
	e.sync(t)
	require.Equal(t, 1, e.originals(t))
	require.NoError(t, e.s.cleanOrphans(bg))
	require.Equal(t, 1, e.originals(t))
	e.expunge(t, "Drafts")
	e.sync(t)
	assert.Zero(t, e.originals(t))
}

func (e *sendEnv) expunge(t *testing.T, folder string) {
	t.Helper()
	c := e.dial(t)
	_, err := c.Select(folder, nil).Wait()
	require.NoError(t, err)
	var all imap.UIDSet
	all.AddRange(1, 0)
	require.NoError(t, c.Store(all, &imap.StoreFlags{Op: imap.StoreFlagsAdd, Silent: true, Flags: []imap.Flag{imap.FlagDeleted}}, nil).Close())
	require.NoError(t, c.Expunge().Close())
}

// A draft from the server that another app sent leaves Godwit with its copy:
// it must not wait under the mail it became. What was changed here stays,
// unless that very text was sent.
func TestDraftSentElsewhereIsLetGo(t *testing.T) {
	const text = "the quotation is attached as we discussed"
	for _, tc := range []struct {
		name, edit, sent, to string
		left                 int
	}{
		{"unchanged", "", text, "bob@example.com", 0},
		{"unchanged, sent with other words", "", "in the end I wrote this", "bob@example.com", 0},
		{"answers in the quote", "and here is one more line for you</p><blockquote data-godwit=\"quote\">On Monday Bob wrote: when? On Friday.</blockquote><p>", "and here is one more line for you\r\n\r\nOn Monday Bob wrote: when?", "bob@example.com", 1},
		{"changed here, sent so", "and here is one more line for you", "and here is one more line for you\r\n\r\nOn Monday Bob wrote:", "Bob <BOB@example.com>", 0},
		{"changed here, not sent", "and here is one more line for you", text, "bob@example.com", 1},
		{"changed here, sent to another", "and here is one more line for you", "and here is one more line for you", "carol@example.com", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newServerDraftsEnv(t, false)
			e.put(t, "Drafts", eml("their@x", "alice@example.com", "bob@example.com", "Quotation", day, text))
			e.sync(t)
			id, err := e.s.OpenServerDraft(bg, e.idOf(t, "their@x"))
			require.NoError(t, err)
			if tc.edit != "" {
				d, err := e.s.GetDraft(bg, id)
				require.NoError(t, err)
				d.HTML = "<p>" + tc.edit + "</p>"
				_, err = e.s.SaveDraft(bg, d)
				require.NoError(t, err)
			}
			e.expunge(t, "Drafts")
			e.put(t, "Sent", eml("sent@x", "alice@example.com", tc.to, "Quotation", time.Now().Add(time.Minute).Format(time.RFC1123Z), tc.sent))
			e.sync(t)
			assert.Equal(t, tc.left, e.count(t, "SELECT count(*) FROM drafts"))
		})
	}
}

// GetThread itself says which messages are drafts, however they came to be
// in Drafts, and leaves out one that just left it.
func TestThreadMarksDrafts(t *testing.T) {
	e := newSyncEnv(t, testmail.Gmail())
	m := e.im.AddGmail(msg("draft@x"), nil, testmail.GmailDrafts, testmail.GmailAllMail)
	e.im.AddGmail(eml("mine@x", "alice@example.com", "bob@example.com", "s", day, "sent"), nil, testmail.GmailSent, testmail.GmailAllMail)
	e.sync(t)
	read := func(mid string) []MessageSummary {
		th, err := e.s.GetThread(bg, int64(e.count(t, "SELECT thread_id FROM messages WHERE message_id = ?", mid)))
		require.NoError(t, err)
		return th.Messages
	}
	require.Len(t, read("draft@x"), 1)
	assert.True(t, read("draft@x")[0].Draft)
	assert.False(t, read("mine@x")[0].Draft)
	m.Unlabel(testmail.GmailDrafts)
	m.Unlabel(testmail.GmailAllMail)
	require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, []backend.FolderRef{testmail.GmailDrafts}))
	assert.Empty(t, read("draft@x"))
}

// A draft Godwit opened, then sent from Gmail, shows as sent at once, though
// it keeps the draft's Message-ID, and stays in Sent on the server. Whether
// Gmail turns the draft itself into the mail or makes a new one, no card of
// the draft is left.
func TestOpenedDraftSentInGmailShowsAsSent(t *testing.T) {
	for _, same := range []bool{true, false} {
		for _, edited := range []bool{false, true} {
			t.Run(fmt.Sprintf("same message %v, edited %v", same, edited), func(t *testing.T) {
				e := newSendEnv(t, false, testmail.Gmail())
				raw := eml("their@x", "alice@example.com", "bob@example.com", "Quotation", day, "the quotation is attached as we discussed")
				m := e.im.AddGmail(raw, nil, testmail.GmailDrafts, testmail.GmailAllMail)
				e.sync(t)
				id, err := e.s.OpenServerDraft(bg, e.idOf(t, "their@x"))
				require.NoError(t, err)
				if edited {
					d, err := e.s.GetDraft(bg, id)
					require.NoError(t, err)
					d.HTML = "<p>something else that nobody has sent yet</p>"
					_, err = e.s.SaveDraft(bg, d)
					require.NoError(t, err)
				}
				m.Unlabel(testmail.GmailDrafts)
				if same {
					m.Label(testmail.GmailSent)
				} else {
					m.Unlabel(testmail.GmailAllMail)
					e.im.AddGmail(raw, nil, testmail.GmailSent, testmail.GmailAllMail)
				}
				for range 2 {
					require.NoError(t, e.s.syncNow(bg, e.acc.ID, false, []backend.FolderRef{testmail.GmailSent, testmail.GmailDrafts}))
				}
				page, err := e.s.ListMessages(bg, View{FolderID: int64(e.count(t, "SELECT id FROM folders WHERE role = 'sent'"))}, "", 10)
				require.NoError(t, err)
				require.Len(t, page.Items, 1, "the mail sent")
				th, err := e.s.GetThread(bg, page.Items[0].ThreadID)
				require.NoError(t, err)
				require.Len(t, th.Messages, 1)
				assert.False(t, th.Messages[0].Draft)
				assert.Equal(t, map[bool]int{true: 1, false: 0}[edited], e.count(t, "SELECT count(*) FROM drafts"))
				e.idle(t)
				e.sync(t)
				assert.Len(t, e.rawOnServer(t, testmail.GmailSent), 1, "left on the server")
			})
		}
	}
}

// Sent from Godwit, an opened draft leaves its thread at once: neither its
// card nor its copy on the server waits there for the next sync.
func TestOpenedDraftSentHereLeavesAtOnce(t *testing.T) {
	e := newServerDraftsEnv(t, false)
	e.put(t, "INBOX", eml("q@x", "bob@example.com", "alice@example.com", "Quotation", day, "can you send it?"))
	e.put(t, "Drafts", eml("their@x", "alice@example.com", "bob@example.com", "Re: Quotation", day, "here it is", "In-Reply-To: <q@x>", "References: <q@x>"))
	e.sync(t)
	th := int64(e.count(t, "SELECT thread_id FROM messages WHERE message_id = 'q@x'"))
	id, err := e.s.OpenServerDraft(bg, e.idOf(t, "their@x"))
	require.NoError(t, err)
	require.NoError(t, e.s.Send(bg, id))
	got, err := e.s.GetThread(bg, th)
	require.NoError(t, err)
	assert.Empty(t, got.OwnDrafts)
	require.Len(t, got.Messages, 1)
	assert.False(t, got.Messages[0].Draft)
}

// A draft with a compose window open, or changed since it was looked at, stays.
func TestLetGoRechecks(t *testing.T) {
	e := newServerDraftsEnv(t, false)
	d := e.newDraftTo(t, "mine", "my text")
	gone, err := e.s.letGo(bg, d.ID, d.Revision-1)
	require.NoError(t, err)
	assert.False(t, gone, "changed since")
	gone, err = e.s.letGo(bg, d.ID, d.Revision)
	require.NoError(t, err)
	assert.True(t, gone)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM drafts"))
}

// What Exchange changes in place is never opened from an original kept.
func TestOriginalsNeedNewRefs(t *testing.T) {
	assert.True(t, newRefOnEdit(auth.IMAP))
	assert.True(t, newRefOnEdit(auth.JMAP))
	assert.False(t, newRefOnEdit(auth.Graph))
	assert.False(t, newRefOnEdit(auth.EWS))
}

// Only an extra connection's refusal leaves the account signed in: a server
// refuses one connection too many as it does a wrong password.
func TestExtraConnectionRefusedKeepsAccount(t *testing.T) {
	e := newServerDraftsEnv(t, false)
	e.im.SetPassword("changed")
	status := "SELECT count(*) FROM accounts WHERE status = 'reauth_required'"
	_, _, err := e.s.dial(bg, e.acc.ID, true)
	require.ErrorIs(t, err, backend.ErrAuthFailed)
	assert.Zero(t, e.count(t, status))
	_, _, err = e.s.dialAccount(bg, e.acc.ID)
	require.ErrorIs(t, err, backend.ErrAuthFailed)
	assert.Equal(t, 1, e.count(t, status))
}

// One folder of each role is watched, however many have it.
func TestWatchesOneFolderOfEachRole(t *testing.T) {
	e := newServerDraftsEnv(t, false)
	for _, name := range []string{"A/Sent", "B/Sent"} {
		_, err := e.s.db.Execute(bg, "INSERT INTO folders(account_id, name, role, server_ref) VALUES (?, ?, 'sent', ?)", e.acc.ID, name, name)
		require.NoError(t, err)
	}
	own, watch := e.s.ownFolders(bg, e.acc.ID)
	assert.Len(t, own, 4)
	assert.Equal(t, []backend.FolderRef{"Sent", "Drafts"}, watch)
}

// A mail sent long after a draft's copy went, in the same words, is not it.
func TestLaterMailInTheSameWordsKeepsDraft(t *testing.T) {
	e := newServerDraftsEnv(t, false)
	const words = "and here is one more line for you"
	d := e.newDraftTo(t, "Quotation", words)
	_, err := e.s.db.Execute(bg, `INSERT INTO server_drafts(account_id, draft_id, token, message_id_hdr, revision, folder, state, seen, created_at, gone_at)
		VALUES (?1, ?2, 'tok', 'gone@x', 0, 'Drafts', 'gone', 1, ?3, ?3)`, e.acc.ID, d.ID, e.clock.Now().Add(-90*24*time.Hour).Unix())
	require.NoError(t, err)
	e.put(t, "Sent", eml("old@x", "alice@example.com", "bob@example.com", "Quotation", day, words))
	e.sync(t)
	_, err = e.s.db.Execute(bg, "UPDATE messages SET date = ? WHERE message_id = 'old@x'", e.clock.Now().Add(-48*time.Hour).Unix())
	require.NoError(t, err)
	_, err = e.s.letGoSettled(bg, e.acc.ID)
	require.NoError(t, err)
	assert.Equal(t, 1, e.count(t, "SELECT count(*) FROM drafts"))
}

// A watch the server drops is made again, not left to the next Watch session.
func TestOwnWatchReconnects(t *testing.T) {
	setFor(t, &ownRetry, 20*time.Millisecond)
	setFor(t, &ownPace, time.Millisecond)
	e := newServerDraftsEnv(t, false) // no worker: these watches alone
	ctx, cancel := context.WithCancel(bg)
	var wg sync.WaitGroup
	defer wg.Wait()
	defer cancel()
	var wakes atomic.Int64
	require.True(t, e.s.watchOwn(ctx, e.acc.ID, &wg, func([]backend.FolderRef) { wakes.Add(1) }))
	logins := e.im.Logins()
	require.Eventually(t, func() bool { e.im.DropIdles(); return e.im.Logins() >= logins+2 }, 5*time.Second, 50*time.Millisecond)
	n := wakes.Load()
	e.put(t, "Sent", msg("sent@x"))
	require.Eventually(t, func() bool { return wakes.Load() > n }, 5*time.Second, 10*time.Millisecond)
}

// With nothing asking for a sync: a draft sent from Gmail leaves its thread
// and the mail sent shows there, whether Gmail relabels the draft or makes a
// new mail of it, and whether or not Godwit had opened it.
func TestWorkerTurnsDraftSentInGmailIntoMail(t *testing.T) {
	for _, same := range []bool{true, false} {
		for _, opened := range []bool{false, true} {
			t.Run(fmt.Sprintf("same message %v, opened %v", same, opened), func(t *testing.T) {
				e, _ := newWorkerEnv(t, testmail.Gmail())
				raw := eml("their@x", "alice@example.com", "bob@example.com", "Quotation", day, "the quotation is attached as we discussed")
				m := e.im.AddGmail(raw, nil, testmail.GmailDrafts, testmail.GmailAllMail)
				require.Eventually(t, func() bool { return e.shows(t, "their@x", "drafts") == 1 && e.originals(t) == 1 }, 5*time.Second, 10*time.Millisecond)
				if opened {
					_, err := e.s.OpenServerDraft(bg, e.idOf(t, "their@x"))
					require.NoError(t, err)
				}
				start := time.Now()
				m.Unlabel(testmail.GmailDrafts)
				if same {
					m.Label(testmail.GmailSent)
				} else {
					m.Unlabel(testmail.GmailAllMail)
					e.im.AddGmail(raw, nil, testmail.GmailSent, testmail.GmailAllMail)
				}
				require.Eventually(t, func() bool {
					page, err := e.s.ListMessages(bg, View{FolderID: int64(e.count(t, "SELECT id FROM folders WHERE role = 'sent'"))}, "", 10)
					if err != nil || len(page.Items) != 1 {
						return false
					}
					th, err := e.s.GetThread(bg, page.Items[0].ThreadID)
					return err == nil && len(th.Messages) == 1 && !th.Messages[0].Draft && len(th.OwnDrafts) == 0
				}, 10*time.Second, 10*time.Millisecond)
				t.Logf("shown as sent after %v", time.Since(start))
				require.Eventually(t, func() bool { return e.count(t, "SELECT count(*) FROM drafts") == 0 }, 5*time.Second, 10*time.Millisecond)
			})
		}
	}
}

// With nothing asking for a sync: a reply sent from Godwit shows in its
// thread once the undo time is over.
func TestWorkerShowsReplySentHere(t *testing.T) {
	e, _ := newWorkerEnv(t)
	e.put(t, "INBOX", eml("q@x", "bob@example.com", "alice@example.com", "Quotation", day, "can you send it?"))
	require.Eventually(t, func() bool { return e.shows(t, "q@x", "inbox") == 1 }, 5*time.Second, 10*time.Millisecond)
	d, err := e.s.NewDraft(bg, e.acc.ID, "reply", e.idOf(t, "q@x"))
	require.NoError(t, err)
	d.HTML = "<p>here it is</p>"
	d, err = e.s.SaveDraft(bg, d)
	require.NoError(t, err)
	th := int64(e.count(t, "SELECT thread_id FROM messages WHERE message_id = 'q@x'"))
	require.NoError(t, e.s.Send(bg, d.ID))
	e.clock.Advance(UndoSendWindow)
	start := time.Now()
	require.Eventually(t, func() bool {
		got, err := e.s.GetThread(bg, th)
		return err == nil && len(got.Messages) == 2 && len(got.OwnDrafts) == 0 && !got.Messages[1].Draft
	}, 10*time.Second, 10*time.Millisecond)
	t.Logf("shown after %v", time.Since(start))
}
