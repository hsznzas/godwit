package core

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/backend/imapbackend"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQuickPollWait(t *testing.T) {
	now := time.Now()
	q := &quickPoll{every: 20 * time.Second, due: now.Add(time.Minute)}
	assert.Equal(t, time.Minute, q.wait(now, false), "nobody is around")
	assert.Equal(t, 20*time.Second, q.wait(now, true))
	q.due = now.Add(5 * time.Second)
	assert.Equal(t, 5*time.Second, q.wait(now, true), "the regular round is not put off")
	q.due = now.Add(-time.Second)
	assert.Zero(t, q.wait(now, true))

	q.due = now.Add(time.Minute)
	q.busy(time.Second)
	assert.Equal(t, time.Minute, q.wait(now, true), "the server asked to slow down")
	later := now.Add(quickPollCalm + time.Minute)
	q.due = later.Add(time.Minute)
	assert.Equal(t, 20*time.Second, q.wait(later, true))
}

func TestBusyBackOff(t *testing.T) {
	assert.Equal(t, 90*time.Second, busyBackOff(fmt.Errorf("graph: %w", &conn.BusyError{BackOff: 90 * time.Second})))
	assert.Zero(t, busyBackOff(backend.ErrUnsupported))
}

// While the window is in front, and a while after, a polled account's inbox
// is checked between the regular rounds; the other folders wait for those.
func TestWorkerQuickPollsWhileTheUserIsAround(t *testing.T) {
	setFor(t, &imapbackend.PollInterval, time.Hour)
	setFor(t, &imapbackend.QuickPoll, 50*time.Millisecond)
	setFor(t, &quickPollFor, 10*time.Minute)
	e, ch := newWorkerEnv(t, testmail.WithoutIdle())
	slow := func() bool {
		e.s.workersMu.Lock()
		defer e.s.workersMu.Unlock()
		return e.s.workers[e.acc.ID].poll.slow.Load()
	}
	require.Eventually(t, slow, 5*time.Second, 5*time.Millisecond, "with no window, the worker waits for the regular round")

	ui := WithUISession(t.Context(), e.s)
	e.put(t, "INBOX", msg("waiting@x"))
	require.NoError(t, e.s.SetUIForeground(ui, true)) // does not wait out the hour
	waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	for range 3 { // past the full rounds the window's coming asked for
		waitEvent(t, ch, events.SyncFinished, 5*time.Second)
	}

	e.put(t, "Archive", msg("arch@x"))
	e.put(t, "INBOX", msg("front@x"))
	ev := waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	assert.Equal(t, []int64{e.idOf(t, "front@x")}, ev.MessageIDs)
	require.NoError(t, e.s.SetUIForeground(ui, false))
	e.put(t, "INBOX", msg("browser@x"))
	waitEvent(t, ch, events.MessageReceived, 5*time.Second)
	assert.Zero(t, e.count(t, "SELECT count(*) FROM messages WHERE message_id = 'arch@x'"), "Archive waits for a regular round")

	e.s.uiMu.Lock()
	e.s.uiLeftAt = time.Now().Add(-quickPollFor)
	e.s.uiMu.Unlock()
	require.Eventually(t, slow, 5*time.Second, 5*time.Millisecond, "long after the window, only the regular rounds are left")
}

// An account whose server pushes is not polled, whoever is around.
func TestWorkerQuickPollLeavesIdleAlone(t *testing.T) {
	setFor(t, &imapbackend.QuickPoll, 20*time.Millisecond)
	e, ch := newWorkerEnv(t)
	require.NoError(t, e.s.SetUIForeground(WithUISession(t.Context(), e.s), true))
	time.Sleep(300 * time.Millisecond)
	for len(ch) > 0 {
		<-ch
	}
	time.Sleep(300 * time.Millisecond)
	for len(ch) > 0 {
		assert.NotEqual(t, events.SyncFinished, (<-ch).Type, "a round with nothing to fetch")
	}
}

// The window coming to the front does not hurry an account whose server
// asked to slow down.
func TestWakeSlowPollsSparesABusyServer(t *testing.T) {
	calm, busy, pushed := &worker{wake: make(chan struct{}, 1)}, &worker{wake: make(chan struct{}, 1)}, &worker{wake: make(chan struct{}, 1)}
	calm.poll.slow.Store(true)
	busy.poll.slow.Store(true)
	busy.poll.busy(time.Second)
	s := &Service{workers: map[int64]*worker{1: calm, 2: busy, 3: pushed}}
	s.wakeSlowPolls()
	assert.Len(t, calm.wake, 1)
	assert.Empty(t, busy.wake)
	assert.Empty(t, pushed.wake)
}

// A check in between that was widened to every folder counts as the regular
// round: the next one is a whole interval later.
func TestWidenedQuickPollIsARegularRound(t *testing.T) {
	setFor(t, &imapbackend.PollInterval, time.Hour)
	setFor(t, &imapbackend.QuickPoll, time.Hour)
	e := newSyncEnv(t, testmail.WithoutIdle())
	q := &quickPoll{quick: true, due: time.Now().Add(-time.Second)}
	aw := &accountWatch{quick: q}
	ctx, cancel := context.WithCancel(bg)
	setFor(t, &afterWorkerSync, func(int64, []backend.FolderRef) { cancel() })
	_, _, err := e.s.syncRound(ctx, e.acc.ID, aw, make(chan struct{}), nil, time.Time{})
	require.NoError(t, err)
	assert.Greater(t, time.Until(q.due), 50*time.Minute)
}
