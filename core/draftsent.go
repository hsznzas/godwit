package core

import (
	"context"
	"log/slog"
	"os"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/egoist/mygo/plugins/sqlite"
	"github.com/godwit-email/godwit/core/events"
	"github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// sentTextMin: a draft with less text than this is not told from another
// mail by its text.
const sentTextMin = 20

// letGoSettled deletes the account's drafts whose copy in the server's Drafts
// folder is gone when nothing is lost by it, and reports how many: a draft
// opened from the server and not changed here since, which another app sent,
// changed or deleted; and one whose text was sent from another app. Left
// here, it would wait under the very mail it became, as if not sent. A draft
// changed here, queued, or open in a compose window stays.
func (s *Service) letGoSettled(ctx context.Context, accountID int64) (int, error) {
	now := s.clk().Now()
	if _, err := s.db.Execute(ctx, "UPDATE server_drafts AS sd SET gone_at = ? WHERE sd.account_id = ? AND sd.gone_at = 0 AND sd.state = 'stored' AND sd.seen = 1 AND NOT "+serverCopyHere, now.Unix(), accountID); err != nil {
		return 0, err
	}
	rows, err := s.db.Query(ctx, `SELECT d.id, d.revision = sd.revision AND sd.adopted, sd.created_at, d.revision, sd.gone_at FROM server_drafts sd JOIN drafts d ON d.id = sd.draft_id
		WHERE sd.account_id = ? AND d.account_id = sd.account_id AND sd.state IN ('stored', 'gone') AND sd.seen = 1 AND sd.gone_at > ? AND NOT `+serverCopyHere+`
		AND NOT EXISTS (SELECT 1 FROM server_drafts n WHERE n.draft_id = sd.draft_id AND n.id > sd.id AND n.state IN ('stored', 'appending'))
		AND d.id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL)`, accountID, now.Add(-sentWindow).Unix())
	if err != nil {
		return 0, err
	}
	n := 0
	for _, r := range rows.Values {
		id, settled := store.Int(r[0]), store.Int(r[1]) != 0
		if s.IsComposeOpen(id) {
			continue
		}
		if !settled {
			if settled, err = s.sentElsewhere(ctx, id, store.Int(r[2]), store.Int(r[4])+int64(sentWindow/time.Second)); err != nil {
				slog.Warn("draft not compared with the mail sent", "draft", id, "err", err)
			}
		}
		if !settled {
			continue
		}
		gone, err := s.letGo(ctx, id, store.Int(r[3]))
		if err != nil {
			if ctx.Err() != nil {
				return n, ctx.Err()
			}
			slog.Warn("draft settled on the server not let go", "draft", id, "err", err)
			continue
		}
		if gone {
			n++
		}
	}
	return n, nil
}

// letGo deletes draft id if it is still at revision and nothing uses it: no
// compose window, no run of Wit's, no outbox item. Its copy that left Drafts
// is not looked for on the server: it may be the mail sent.
func (s *Service) letGo(ctx context.Context, id, revision int64) (bool, error) {
	// No run starts or approval appears until the delete. A busy ledger is not
	// waited for: an approval that holds it may wait for this account's sync.
	if !s.ledger.mu.TryLock() {
		return false, nil // the next round tries again
	}
	defer s.ledger.mu.Unlock()
	s.editMu.Lock()
	defer s.editMu.Unlock()
	busy, err := s.draftInUse(ctx, id)
	if err != nil || busy || s.IsComposeOpen(id) {
		return false, err
	}
	const still = "EXISTS (SELECT 1 FROM drafts d WHERE d.id = ? AND d.revision = ? AND d.id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL))"
	rs, err := s.db.DurableTransaction(ctx, []sqlite.Statement{
		{SQL: "UPDATE server_drafts AS sd SET state = 'removed' WHERE sd.draft_id = ? AND NOT " + serverCopyHere + " AND " + still, Args: []any{id, id, revision}},
		{SQL: "DELETE FROM drafts WHERE id = ? AND " + still, Args: []any{id, id, revision}},
	})
	if err != nil || rs[1].Changes == 0 {
		return false, err
	}
	s.bus.Publish(events.Event{Type: events.DraftsChanged})
	s.serverDraftFlush.Delete(id)
	return true, os.RemoveAll(s.draftDir(id))
}

// sentElsewhere reports whether a mail sent since then, from draft id's
// account, with its subject and to its recipients, starts with all the text
// the draft has.
func (s *Service) sentElsewhere(ctx context.Context, id, since, until int64) (bool, error) {
	d, err := s.GetDraft(ctx, id)
	if err != nil {
		return false, err
	}
	if len(d.Attachments) > 0 || len(d.Bcc) > 0 {
		return false, nil // whether those went too is not known
	}
	text := bareText(mail.HTMLToText(d.HTML)) // the quote too: answers may be written in it
	if len([]rune(text)) < sentTextMin {
		return false, nil
	}
	rows, err := s.db.Query(ctx, `SELECT IFNULL(`+store.BodyTextSQL("m")+`, ''), IFNULL(m.to_addrs, ''), IFNULL(m.cc_addrs, '') FROM messages m
		WHERE m.account_id = ? AND m.date BETWEEN ? AND ? AND m.subject = ? AND EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id
			WHERE l.message_id = m.id AND COALESCE(NULLIF(f.role_override, ''), f.role) = 'sent' AND l.shown) ORDER BY m.date DESC LIMIT 20`, d.AccountID, since-int64(sentSlack), until, d.Subject)
	if err != nil {
		return false, err
	}
	for _, r := range rows.Values {
		if strings.HasPrefix(bareText(store.BodyString(r[0])), text) &&
			sameAddrs(d.To, jsonList(store.Str(r[1]))) && sameAddrs(d.Cc, jsonList(store.Str(r[2]))) {
			return true, nil
		}
	}
	return false, nil
}

// sentSlack, in seconds, allows for a server's clock behind this one's.
const sentSlack = 120

// sentWindow is how long after its copy went, about, a draft is looked for in
// the mail sent: Sent may be read a round after Drafts. A later mail with the
// same words is another mail.
const sentWindow = 24 * time.Hour

// bareText is s without white space and quote marks, which apps write their
// own way.
func bareText(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) || r == '>' {
			return -1
		}
		return r
	}, s)
}

// sameAddrs reports whether a and b are the same addresses, in any order.
func sameAddrs(a, b []string) bool {
	keys := func(list []string) []string {
		out := make([]string, 0, len(list))
		for _, v := range list {
			out = append(out, mail.AddrKey(v))
		}
		slices.Sort(out)
		return slices.Compact(out)
	}
	return slices.Equal(keys(a), keys(b))
}
