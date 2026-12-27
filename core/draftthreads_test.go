package core

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/godwit-email/godwit/core/internal/testclock"
)

// draftStore is an account with an inbox of six conversations, and drafts:
// 1 none, 2 a new one on the server, 3 an old one there, 4 one being written
// here, 5 one on its way out, 6 one deleted on the server.
func draftStore(t *testing.T) (*Service, time.Time) {
	t.Helper()
	s := countsStore(t, 1)
	now := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	s.SetClockForTest(testclock.New(now))
	for _, q := range []string{
		`DELETE FROM drafts`, `DELETE FROM threads`, `DELETE FROM messages`, `DELETE FROM folders`, `DELETE FROM accounts`,
		`INSERT INTO accounts(id, email) VALUES (1, 'a@example.com')`,
		`INSERT INTO folders(id, account_id, name, role) VALUES (1, 1, 'INBOX', 'inbox'), (2, 1, 'Drafts', 'drafts'), (3, 1, 'All', 'all')`,
	} {
		_, err := s.db.Execute(t.Context(), q)
		require.NoError(t, err, q)
	}
	put := func(id, thread, folder int64, at time.Time, flags string) {
		_, err := s.db.Execute(t.Context(), `INSERT INTO messages(id, account_id, thread_id, message_id, subject, from_addr, date, flags) VALUES (?, 1, ?, ?, 's', 'b@example.com', ?, ?)`, id, thread, id, at.Unix(), flags)
		require.NoError(t, err)
		_, err = s.db.Execute(t.Context(), `INSERT INTO message_locations(message_id, folder_id, shown, server_ref, entered_at, date) VALUES (?, ?, 1, ?, 0, ?)`, id, folder, id, at.Unix())
		require.NoError(t, err)
	}
	for th := int64(1); th <= 6; th++ {
		_, err := s.db.Execute(t.Context(), `INSERT INTO threads(id, account_id, subject, last_date) VALUES (?, 1, 's', ?)`, th, now.Unix()-th)
		require.NoError(t, err)
		put(th, th, 1, now.Add(-time.Duration(th)*time.Second), "")
	}
	put(12, 2, 2, now.AddDate(0, 0, -29), `\Draft`)
	put(13, 3, 2, now.AddDate(0, 0, -40), `\Draft`)
	put(16, 6, 2, now, `\Draft \Deleted`)
	for _, d := range []struct{ id, source int64 }{{1, 4}, {2, 5}} {
		_, err := s.db.Execute(t.Context(), `INSERT INTO drafts(id, account_id, mode, source_message_id, updated_at) VALUES (?, 1, 'reply', ?, ?)`, d.id, d.source, now.Unix())
		require.NoError(t, err)
	}
	_, err := s.db.Execute(t.Context(), `INSERT INTO outbox(account_id, draft_id, state) VALUES (1, 2, 'queued')`)
	require.NoError(t, err)
	return s, now
}

func TestThreadsWithDrafts(t *testing.T) {
	s, _ := draftStore(t)
	inbox := View{Unified: "inbox"}
	page, err := s.ListThreads(t.Context(), inbox, "", 10)
	require.NoError(t, err)
	got := map[int64]bool{}
	for _, it := range page.Items {
		got[it.ID] = it.HasDraft
	}
	assert.Equal(t, map[int64]bool{1: false, 2: true, 3: true, 4: true, 5: false, 6: false}, got)
	msgs, err := s.ListMessages(t.Context(), inbox, "", 10)
	require.NoError(t, err)
	require.Len(t, msgs.Items, 6)
	for _, m := range msgs.Items {
		assert.Equal(t, got[m.ThreadID], m.HasDraft, "message of thread %d", m.ThreadID)
	}
}

// Only a draft of the past month lists its conversation, in the view asked
// for, and the pages follow on.
func TestDraftedView(t *testing.T) {
	s, _ := draftStore(t)
	for _, v := range []View{{Unified: "inbox", Drafted: true}, {FolderID: 1, Drafted: true}} {
		var threads, msgs []int64
		for cursor := ""; ; {
			page, err := s.ListThreads(t.Context(), v, cursor, 1)
			require.NoError(t, err)
			for _, it := range page.Items {
				threads = append(threads, it.ID)
			}
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		for cursor := ""; ; {
			page, err := s.ListMessages(t.Context(), v, cursor, 1)
			require.NoError(t, err)
			for _, m := range page.Items {
				msgs = append(msgs, m.ID)
			}
			if cursor = page.NextCursor; cursor == "" {
				break
			}
		}
		assert.Equal(t, []int64{2, 4}, threads, "%+v", v)
		assert.Equal(t, []int64{2, 4}, msgs, "%+v", v)
	}
}

// The drafts are found through the Drafts folders' index, not by reading all mail.
func TestDraftThreadsPlan(t *testing.T) {
	s, _ := draftStore(t)
	p := plan(t, s, draftThreads(nil), draftThreadsArgs(0)...)
	assert.NotRegexp(t, `SCAN (m|dl)\b`, p)
}
