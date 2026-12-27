package core

import (
	"context"
	"strings"

	"github.com/godwit-email/godwit/core/store"
)

// draftThreads selects the conversations with a draft waiting in them, within
// scope sc: one kept in the account's Drafts folder, or a reply or forward
// being written here and not on its way out. Bind draftThreadsArgs. The cross join reads the
// few Drafts folders first, not every message's folders.
func draftThreads(sc *accessScope) string {
	return `SELECT m.thread_id FROM folders df CROSS JOIN message_locations dl ON dl.folder_id = df.id JOIN messages m ON m.id = dl.message_id
		WHERE COALESCE(NULLIF(df.role_override, ''), df.role) = 'drafts' AND dl.shown AND m.date >= ? AND ` + notPurgedCond + ` AND ` + sc.messages("m") + `
		UNION SELECT m.thread_id FROM drafts d JOIN messages m ON m.id = d.source_message_id
		WHERE d.updated_at >= ? AND d.id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL) AND ` + sc.drafts("d")
}

// draftThreadsArgs are draftThreads's: drafts dated since, in Unix seconds.
func draftThreadsArgs(since int64) []any { return []any{since, since} }

// draftedSince is how old a draft View.Drafted still lists: a month.
func (s *Service) draftedSince() int64 {
	return s.clk().Now().AddDate(0, -1, 0).Unix()
}

// threadsWithDrafts are those of ids with a draft of any age in them.
func (s *Service) threadsWithDrafts(ctx context.Context, sc *accessScope, ids []any) (map[int64]bool, error) {
	if len(ids) == 0 {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, "SELECT thread_id FROM ("+draftThreads(sc)+") WHERE thread_id IN ("+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+")",
		append(draftThreadsArgs(0), ids...)...)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]bool, len(rows.Values))
	for _, r := range rows.Values {
		out[store.Int(r[0])] = true
	}
	return out, nil
}

// fillDrafts sets HasDraft of the summaries.
func (s *Service) fillDrafts(ctx context.Context, sc *accessScope, items []ThreadSummary) error {
	ids := make([]any, len(items))
	for i, t := range items {
		ids[i] = t.ID
	}
	drafted, err := s.threadsWithDrafts(ctx, sc, ids)
	if err != nil {
		return err
	}
	for i := range items {
		items[i].HasDraft = drafted[items[i].ID]
	}
	return nil
}
