package core

import (
	"context"
	"errors"
	"sync/atomic"
	"time"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/conn"
	"github.com/godwit-email/godwit/core/store"
)

// An account whose server cannot push is polled. While the user is around
// (quickPolling), its inbox is also checked between those rounds, as often as
// its backend allows (Description.QuickPoll): a sign-in code is waited for.
var (
	// quickPollFor: how long after the window left the front the inbox is
	// still checked often, as the user waits for a mail in the browser.
	quickPollFor = 10 * time.Minute
	// quickPollCalm: how long an account whose server said it is busy keeps
	// to its regular rounds.
	quickPollCalm = 10 * time.Minute
)

// quickPoll is where a polled account's rounds stand. The worker's goroutine
// alone uses it, but for calm and slow.
type quickPoll struct {
	every time.Duration // Description.QuickPoll; 0 checks at the regular rounds only
	due   time.Time     // the next regular round
	quick bool          // the round under way is a check in between
	calm  atomic.Int64  // no checks in between until then, Unix nanoseconds
	slow  atomic.Bool   // waiting for a regular round: the window coming to the front ends it
}

// busy notes that the server asked to slow down for d.
func (q *quickPoll) busy(d time.Duration) {
	q.calm.Store(time.Now().Add(max(d, quickPollCalm)).UnixNano())
}

// calmed reports whether the server asked to slow down lately.
func (q *quickPoll) calmed(now time.Time) bool { return now.UnixNano() < q.calm.Load() }

// wait is how long until the next round, given whether the user is around.
func (q *quickPoll) wait(now time.Time, around bool) time.Duration {
	d := max(q.due.Sub(now), 0)
	if around && q.every > 0 && !q.calmed(now) {
		d = min(d, q.every)
	}
	return d
}

// quickPolling reports whether the window is in front or was within quickPollFor.
func (s *Service) quickPolling() bool {
	s.uiMu.Lock()
	defer s.uiMu.Unlock()
	return s.uiForegroundLocked() || !s.uiLeftAt.IsZero() && time.Since(s.uiLeftAt) < quickPollFor
}

// awaitPoll waits for a polled account's next round and returns the folders
// it covers: the inbox for a check in between, nil (all) for a regular round
// or a wake.
func (s *Service) awaitPoll(ctx context.Context, id int64, q *quickPoll, poll time.Duration, wake <-chan struct{}) []backend.FolderRef {
	if !q.quick {
		q.due = time.Now().Add(poll)
	}
	q.quick = false
	q.slow.Store(q.every > 0) // before the window's state is read, so its change is not missed
	defer q.slow.Store(false)
	around := s.quickPolling()
	if around {
		q.slow.Store(false)
	}
	t := time.NewTimer(q.wait(time.Now(), around))
	defer t.Stop()
	select {
	case <-t.C:
	case <-wake:
		return nil
	case <-ctx.Done():
		return nil
	}
	if !time.Now().Before(q.due) {
		return nil
	}
	refs := s.inboxRefs(ctx, id)
	q.quick = len(refs) > 0
	return refs
}

// inboxRefs are the account's inbox folders on the server; none on an error,
// which the next round reports.
func (s *Service) inboxRefs(ctx context.Context, id int64) []backend.FolderRef {
	rows, err := s.db.Query(ctx, "SELECT server_ref FROM folders WHERE account_id = ? AND role = 'inbox' AND server_ref IS NOT NULL", id)
	if err != nil {
		return nil
	}
	refs := make([]backend.FolderRef, 0, len(rows.Values))
	for _, r := range rows.Values {
		refs = append(refs, backend.FolderRef(store.Str(r[0])))
	}
	return refs
}

// wakeSlowPolls has every polled account that waits for its regular round
// sync now, but for one whose server is busy: the window came to the front.
func (s *Service) wakeSlowPolls() {
	s.workersMu.Lock()
	defer s.workersMu.Unlock()
	for _, w := range s.workers {
		if w.poll.slow.Load() && !w.poll.calmed(time.Now()) {
			select {
			case w.wake <- struct{}{}:
			default: // one is already pending
			}
		}
	}
}

// busyBackOff is how long the server asked to be left alone, 0 if err is not that.
func busyBackOff(err error) time.Duration {
	var busy *conn.BusyError
	if errors.As(err, &busy) {
		return busy.BackOff
	}
	return 0
}
