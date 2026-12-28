package core

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/mailsync"
	"github.com/godwit-email/godwit/core/store"
)

// View selects what a list shows: one folder, a unified view ("inbox",
// "starred"), an identity's mailbox ("identity:<id>", IdentityView) or one
// label's mail across accounts. Exactly one is set.
type View struct {
	FolderID  int64
	Unified   string
	LabelID   int64
	AccountID int64
	// Drafted narrows the view to conversations with a draft of the past month.
	Drafted bool `json:",omitempty"`
}

// ThreadSummary is a conversation as listed. Count, Unread and Flagged cover the whole thread.
type ThreadSummary struct {
	ID, AccountID    int64
	Subject, Snippet string
	From             string
	Participants     []string
	Count, Unread    int
	Flagged          int // messages starred
	LastDate         time.Time
	HasAttachments   bool
	HasDraft         bool // a draft waits in it (draftThreads)
	Security         gomail.SecurityReport
	// UnsubscribeMessageID is the newest non-junk, non-archive message in the
	// thread with a valid stored List-Unsubscribe header (0 for none).
	UnsubscribeMessageID int64 `json:",omitempty"`
}

// ThreadPage is one page of threads.
type ThreadPage struct {
	Items      []ThreadSummary
	NextCursor string
}

// Thread is a conversation with its messages, oldest first. A message the
// server keeps in several folders (Gmail's INBOX, labels and All Mail) is one
// message, in all of its FolderIDs. One in the account's Sent folder is your
// own mail and reads as read (\Seen), as ListThreads counts it, whatever the
// server's flags; a list's mail through the user's address (fromSelf's
// rewritten) does not. ReplyTarget is the message a reply to the whole thread
// answers: the newest that is not the user's own forward, whose recipient the
// reply is not for; 0 when all are, and the newest then is the one.
type Thread struct {
	ID          int64
	Subject     string
	Messages    []MessageSummary
	ReplyTarget int64
	// Drafts are the drafts a program wrote (FromProgram) that answer or
	// forward a message of the thread and are not in the outbox, oldest first:
	// the reply bar names the newest, to open in the compose window (ADR 0043).
	Drafts []Draft
	// OwnDrafts are the user's own such drafts, oldest first, which the reader
	// shows as cards: every draft that marks the conversation in the list is
	// in it. Read for the interface alone; a program lists drafts itself.
	OwnDrafts []Draft `json:",omitempty"`
}

// ListThreads lists threads with at least one message in the view, newest first.
func (s *Service) ListThreads(ctx context.Context, v View, cursor string, limit int) (ThreadPage, error) {
	sc := s.accessScope(ctx)
	limit = clampLimit(limit)
	lq, err := s.listCond(ctx, v) // viewCond, plus a folder's exclusions or an identity's mailbox (ADR 0052)
	if err != nil {
		return ThreadPage{}, err
	}
	if v.Drafted {
		lq.drafted = draftThreads(sc)
		lq.draftedArgs = draftThreadsArgs(s.draftedSince())
	}
	q, args, err := threadsQuery(lq, v, sc, cursor, limit+1)
	if err != nil {
		return ThreadPage{}, err
	}
	rows, err := s.db.Query(ctx, q, args...)
	if err != nil {
		return ThreadPage{}, err
	}
	var page ThreadPage
	for _, r := range rows.Values {
		if len(page.Items) == limit {
			last := page.Items[limit-1]
			page.NextCursor = encodeCursor(last.LastDate.Unix(), last.ID)
			break
		}
		page.Items = append(page.Items, ThreadSummary{ID: store.Int(r[0]), AccountID: store.Int(r[3]), Subject: store.Str(r[1]), LastDate: time.Unix(store.Int(r[2]), 0)})
	}
	if err := s.fillThreads(ctx, page.Items, sc.messages("m")); err != nil { // counts, snippet and people of the mail in the scope
		return ThreadPage{}, err
	}
	if err := s.fillDrafts(ctx, sc, page.Items); err != nil {
		return ThreadPage{}, err
	}
	return page, nil
}

// listThreadsQuery is ListThreads's query of a view by viewCond alone (no
// folderCond or identity mailbox): the view's threads in scope sc after the
// cursor, newest first, at most n.
func listThreadsQuery(v View, sc *accessScope, cursor string, n int) (string, []any, error) {
	cond, args, err := viewCond(v)
	if err != nil {
		return "", nil, err
	}
	return threadsQuery(listQuery{cond: cond, args: args}, v, sc, cursor, n)
}

// threadsQuery is ListThreads's query of q, v's listQuery: the view's
// threads in scope sc after the cursor, newest first, at most n.
func threadsQuery(q listQuery, v View, sc *accessScope, cursor string, n int) (string, []any, error) {
	cond, args := q.cond, slices.Clone(q.args)
	where := "EXISTS (SELECT 1 FROM messages m WHERE m.thread_id = t.id AND " + cond + " AND " + sc.messages("m") + ") AND " + sc.folder(v.FolderID)
	switch {
	case q.threads != "": // a mailbox's conversations, read once, not every conversation walked
		where = q.threads + " AND EXISTS (SELECT 1 FROM messages m WHERE m.thread_id = t.id AND " + q.inThread + " AND " + sc.messages("m") + ") AND " + sc.folder(v.FolderID)
		args = append(slices.Clone(q.threadArgs), q.inArgs...)
	case starredView(v):
		// Starred mail is a small part of all mail: read its threads from
		// messages_flagged (cond holds its term as written) instead of
		// walking every thread and reading its message rows to test the
		// flag. The same threads, so the same order and pages.
		where = "t.id IN (SELECT m.thread_id FROM messages m WHERE " + cond + " AND " + sc.messages("m") + ")"
	}
	if q.drafted != "" { // a few threads: read once, and only they are tested
		where = "t.id IN (" + q.drafted + ") AND " + where
		args = append(slices.Clone(q.draftedArgs), args...)
	}
	last := sc.lastDate("t") // the mail in the scope's: so a page is ordered, and a cursor reads
	if cursor != "" {
		d, id, err := decodeCursor(cursor)
		if err != nil {
			return "", nil, err
		}
		where += " AND (" + last + " < ? OR (" + last + " = ? AND t.id < ?))"
		args = append(args, d, d, id)
	}
	return "SELECT t.id, " + sc.subject("t") + ", " + last + ", t.account_id FROM threads t WHERE " + where +
		" ORDER BY " + last + " DESC, t.id DESC LIMIT ?", append(args, n), nil
}

// starredView reports whether v is the unified starred view or one
// account's ("starred:<id>").
func starredView(v View) bool {
	return v.FolderID == 0 && v.LabelID == 0 && (v.Unified == "starred" || strings.HasPrefix(v.Unified, "starred:"))
}

// fillThreads completes summaries holding their ID from the threads' messages
// that aren't being purged and, when set, meet the condition only on messages m.
func (s *Service) fillThreads(ctx context.Context, items []ThreadSummary, only string) error {
	if len(items) == 0 {
		return nil
	}
	idx := map[int64]int{}
	ids := make([]any, len(items))
	for i, t := range items {
		idx[t.ID], ids[i] = i, t.ID
	}
	if only != "" {
		only = " AND " + only
	}
	ms, err := s.db.Query(ctx, `SELECT thread_id, from_addr, snippet, flags, has_attachments, auth_results, security_status, security_reason, security_scanned_at,
		m.account_id,
		(SELECT COALESCE(NULLIF(role_override, ''), role, '') FROM folders WHERE id = `+shownFolder+`), `+shownFolders+`, m.reply_to, `+listIDIfReplyTo+`, m.id, `+listUnsubscribeCol+` FROM messages m
		WHERE thread_id IN (`+strings.TrimSuffix(strings.Repeat("?,", len(ids)), ",")+`) AND `+notPurgedCond+only+` ORDER BY date DESC, id DESC`, ids...)
	if err != nil {
		return err
	}
	sentIDs, err := s.roleFolderIDs(ctx, "sent")
	if err != nil {
		return err
	}
	mine, err := s.addressSets(ctx) // the account's address and its identities': mail from them is the user's (fromSelf)
	if err != nil {
		return err
	}
	var bareKeys []string
	for _, r := range ms.Values {
		fromAddr := store.Str(r[1])
		if explicitHeaderName(fromAddr) == "" {
			if k := gomail.AddrKey(fromAddr); k != "" && !slices.Contains(bareKeys, k) {
				bareKeys = append(bareKeys, k)
			}
		}
	}
	bookNames, err := s.addressBookNames(ctx, bareKeys)
	if err != nil {
		return err
	}
	var froms []string
	for _, r := range ms.Values {
		froms = append(froms, store.Str(r[1]))
	}
	slPeople, err := s.simpleLoginPeople(ctx, froms) // a reverse alias shows as the person (ADR 0053)
	if err != nil {
		return err
	}
	var blockedFolders map[int64]bool
	var unsubGuardsLoaded bool
	loadUnsubGuards := func() error {
		if unsubGuardsLoaded {
			return nil
		}
		unsubGuardsLoaded = true
		var err error
		blockedFolders, err = s.noUnsubscribeFolders(ctx)
		return err
	}
	seen := map[string]bool{}
	for _, r := range ms.Values {
		t := &items[idx[store.Int(r[0])]]
		if t.AccountID == 0 {
			t.AccountID = store.Int(r[9])
		}
		fromAddr := store.Str(r[1])
		secStatus := store.Str(r[6])
		secReason := store.Str(r[7])
		secScanned := store.Int(r[8])
		var sec gomail.SecurityReport
		if secStatus != "" {
			sec = gomail.DBToSecurityReport(fromAddr, store.Str(r[5]), secStatus, secReason)
		} else if secScanned > 0 {
			sec = gomail.EvaluateSecurity(fromAddr, store.Str(r[5]))
		}
		if gomail.SecurityRank(sec.Status) > gomail.SecurityRank(t.Security.Status) { // a warning on any message is the thread's
			t.Security = sec
		}
		if t.Count == 0 {
			t.Snippet = gomail.Snippet(store.Str(r[2])) // newest first; clean of what an older sync kept
		}
		// A list's mail through the user's address (Google Groups' "via") is
		// its sender's, though Gmail files it in Sent too.
		own, rewritten := fromSelf(mine[store.Int(r[9])], fromAddr, store.Str(r[12]), store.Str(r[13]))
		if role := store.Str(r[10]); t.From == "" && role != "drafts" && !own && (role != "sent" || rewritten) {
			t.From = fromAddr
		}
		t.Count++
		// Read once it is in Sent: your own mail, which another client or an
		// import can leave unflagged.
		flags := store.Str(r[3])
		folderIDs := scanFolderIDs(r[11])
		inSent := !rewritten && slices.ContainsFunc(folderIDs, func(f int64) bool { return slices.Contains(sentIDs, any(f)) })
		if !strings.Contains(flags, `\Seen`) && !inSent {
			t.Unread++
		}
		if strings.Contains(flags, `\Flagged`) {
			t.Flagged++
		}
		t.HasAttachments = t.HasAttachments || store.Int(r[4]) != 0
		if t.UnsubscribeMessageID == 0 {
			if raw := store.Str(r[15]); raw != "" && unsubscribeOf(raw, "", "").Method != "" {
				if err := loadUnsubGuards(); err != nil {
					return err
				}
				if !slices.ContainsFunc(folderIDs, func(f int64) bool { return blockedFolders[f] }) {
					t.UnsubscribeMessageID = store.Int(r[14])
				}
			}
		}
		name := cmp.Or(simpleLoginName(slPeople, fromAddr), explicitHeaderName(fromAddr))
		if name == "" {
			name = cmp.Or(bookNames[gomail.AddrKey(fromAddr)], displayName(fromAddr))
		}
		if k := fmt.Sprint(t.ID, "\x00", name); !seen[k] {
			seen[k] = true
			t.Participants = append(t.Participants, name)
		}
	}
	return nil
}

// leftDrafts is the condition on messages alias m that it is a draft just
// sent, replaced or deleted in another app: gone from Drafts, and hidden in
// All Mail until a round of every folder sees it gone from there too
// (mailsync's hideAllMail).
const leftDrafts = `(EXISTS (SELECT 1 FROM message_locations l JOIN folders f ON f.id = l.folder_id WHERE l.message_id = m.id AND f.role = 'all' AND NOT l.shown AND l.server_ref IS NOT NULL)
	AND NOT EXISTS (SELECT 1 FROM message_locations l WHERE l.message_id = m.id AND l.shown))`

// accountRoles are the roles of the account's folders that have one.
func (s *Service) accountRoles(ctx context.Context, accountID int64) (map[int64]string, error) {
	rows, err := s.db.Query(ctx, "SELECT id, COALESCE(NULLIF(role_override, ''), role) FROM folders WHERE account_id = ? AND (IFNULL(role, '') != '' OR role_override != '')", accountID)
	if err != nil {
		return nil, err
	}
	out := make(map[int64]string, len(rows.Values))
	for _, r := range rows.Values {
		out[store.Int(r[0])] = store.Str(r[1])
	}
	return out, nil
}

// unsent reports whether m is a draft (MessageSummary.Draft), given the roles
// of its account's folders. Not every draft in Drafts is marked \Draft: those
// another program puts there through Gmail are not.
func unsent(m MessageSummary, roles map[int64]string) bool {
	placed := false // where a mail is once sent, received or thrown away
	for _, id := range m.FolderIDs {
		switch roles[id] {
		case "drafts":
			return true
		case "all", "flagged":
		default:
			placed = true
		}
	}
	return !placed && slices.Contains(m.Flags, `\Draft`)
}

// GetThread returns the thread's messages by date ascending.
func (s *Service) GetThread(ctx context.Context, id int64) (Thread, error) {
	sc := s.accessScope(ctx)
	rows, err := s.db.Query(ctx, "SELECT "+sc.subject("t")+", a.email, a.id FROM threads t JOIN accounts a ON a.id = t.account_id WHERE t.id = ? AND "+sc.threads("t"), id)
	if err != nil {
		return Thread{}, err
	}
	if len(rows.Values) == 0 {
		return Thread{}, fmt.Errorf("thread %d not found", id)
	}
	t := Thread{ID: id, Subject: store.Str(rows.Values[0][0])}
	sentID, _, err := mailsync.RoleFolder(ctx, s.db, store.Int(rows.Values[0][2]), "sent")
	if err != nil {
		return Thread{}, err
	}
	selves, err := s.accountAddresses(ctx, store.Int(rows.Values[0][2])) // the account's and its identities'
	if err != nil {
		return Thread{}, err
	}
	roles, err := s.accountRoles(ctx, store.Int(rows.Values[0][2]))
	if err != nil {
		return Thread{}, err
	}
	keys := map[string]bool{}
	for _, a := range selves {
		keys[gomail.AddrKey(a)] = true
	}
	ms, err := s.db.Query(ctx, "SELECT "+msgCols+", m.in_reply_to, m.refs, m.reply_to, "+listIDIfReplyTo+" FROM messages m WHERE m.thread_id = ? AND "+notPurgedCond+" AND NOT "+leftDrafts+" AND "+sc.messages("m")+" ORDER BY m.date, m.id", id)
	if err != nil {
		return Thread{}, err
	}
	for _, r := range ms.Values {
		m := scanSummary(r)
		inReplyTo, refs, replyTo := store.Str(r[msgColCount]), store.Str(r[msgColCount+1]), store.Str(r[msgColCount+2])
		// Sent holds the user's mail, read; not a list's mail through their address.
		_, m.ListMail = fromSelf(keys, m.From, replyTo, store.Str(r[msgColCount+3]))
		if !m.ListMail && sentID != 0 && slices.Contains(m.FolderIDs, sentID) && !slices.Contains(m.Flags, `\Seen`) {
			m.Flags = append(m.Flags, `\Seen`)
		}
		m.Draft = unsent(m, roles)
		t.Messages = append(t.Messages, m)
		// A forward as enqueue sends it. With its subject edited it counts as mail
		// to answer: the compose window still shows who the reply goes to.
		forward := inReplyTo == "" && refs != "" && gomail.IsForwardSubject(m.Subject) && gomail.FromSelf(m.From, replyTo, selves...)
		if !forward {
			t.ReplyTarget = m.ID
		}
	}
	if err := s.fillFromNames(ctx, t.Messages); err != nil {
		return Thread{}, err
	}
	ds, err := s.db.Query(ctx, `SELECT d.id FROM drafts d JOIN messages m ON m.id = d.source_message_id
		WHERE m.thread_id = ? AND (d.from_program = 1 OR ?) AND `+sc.drafts("d")+` AND d.id NOT IN (SELECT draft_id FROM outbox WHERE draft_id IS NOT NULL) ORDER BY d.id`, id, uiSessionFromContext(ctx) != nil)
	if err != nil {
		return Thread{}, err
	}
	for _, r := range ds.Values {
		d, err := s.GetDraft(ctx, store.Int(r[0]))
		if errors.Is(err, errDraftNotFound) {
			continue // deleted since the query: an empty one whose window closed
		}
		if err != nil {
			return Thread{}, err
		}
		if d.FromProgram {
			t.Drafts = append(t.Drafts, s.approvalView(ctx, d))
		} else {
			t.OwnDrafts = append(t.OwnDrafts, d)
		}
	}
	return t, nil
}
