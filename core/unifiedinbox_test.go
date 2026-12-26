package core

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// An account taken out of All Inboxes leaves its list, flat or by
// conversation, and its "mark all read", and keeps its own inbox as it was.
func TestAccountOutOfAllInboxes(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", eml("m@x", "bob@a.example", "alice@example.com", "hi", old, "x"))
	e.sync(t)
	id := e.idOf(t, "m@x")
	rows, err := e.s.db.Query(bg, "SELECT account_id FROM messages WHERE id = ?", id)
	require.NoError(t, err)
	acc := rows.Values[0][0].(int64)
	all := View{Unified: "inbox"}
	listed := func(v View) (threads, messages int) {
		t.Helper()
		tp, err := e.s.ListThreads(bg, v, "", 10)
		require.NoError(t, err)
		mp, err := e.s.ListMessages(bg, v, "", 10)
		require.NoError(t, err)
		return len(tp.Items), len(mp.Items)
	}
	threads, messages := listed(all)
	assert.Equal(t, []int{1, 1}, []int{threads, messages})

	st, err := e.s.GetSettings(bg)
	require.NoError(t, err)
	st.UnifiedInboxHidden = map[int64]bool{acc: true}
	_, err = e.s.SetSettings(bg, st)
	require.NoError(t, err)

	threads, messages = listed(all)
	assert.Equal(t, []int{0, 0}, []int{threads, messages})
	n, err := e.s.MarkAllAsRead(bg, all)
	require.NoError(t, err)
	assert.Zero(t, n, "its mail is not marked read from a list it is not in")
	inbox := e.count(t, "SELECT id FROM folders WHERE role = 'inbox' AND account_id = ?", acc)
	threads, messages = listed(View{FolderID: int64(inbox)})
	assert.Equal(t, []int{1, 1}, []int{threads, messages}, "its own inbox keeps it")
}
