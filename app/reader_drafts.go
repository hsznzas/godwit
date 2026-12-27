package app

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	s "github.com/egoist/mygo/style"
	"github.com/egoist/mygo/ui"
	"github.com/godwit-email/godwit/core"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/icons"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
	"github.com/godwit-email/godwit/internal/richtext"
	"github.com/godwit-email/godwit/internal/theme"
)

// programReply is a reply a program drafted for the open thread (ADR 0043):
// the reply bar names it, and 查看 opens it in the compose window, where the
// user checks it all and sends it as any draft.
type programReply struct {
	id      int64
	preview string // its first words
}

// newProgramReply is the newest of a thread's program drafts (core.Thread.Drafts).
func newProgramReply(ds []core.Draft) programReply {
	if len(ds) == 0 {
		return programReply{}
	}
	d := ds[len(ds)-1]
	return programReply{d.ID, draftPreview(d)}
}

// draftPreview is a draft's first words, on one line.
func draftPreview(d core.Draft) string {
	written, _, _ := gomail.SplitDraft(d.HTML) // without the mail it quotes
	return strings.Join(strings.Fields(richtext.FromComposeHTML(written).PlainText()), " ")
}

// ownDraft is a reply or forward the user left unsent, as its card shows it:
// Godwit's own draft id, or (server) message id in the server's Drafts folder.
type ownDraft struct {
	id      int64
	server  bool
	folder  int64 // a server one's
	preview string
	at      time.Time
}

// card is what the reader scrolls to it by, apart from any message shown.
func (d ownDraft) card() int64 {
	if d.server {
		return d.id
	}
	return -d.id
}

// newOwnDrafts are the cards of a thread's own drafts, oldest first.
func newOwnDrafts(ds []core.Draft) []ownDraft {
	out := make([]ownDraft, len(ds))
	for i, d := range ds {
		out[i] = ownDraft{id: d.ID, preview: draftPreview(d), at: d.UpdatedAt}
	}
	return sortDrafts(out)
}

// withServerDrafts are ds and the drafts of the thread's msgs kept on the
// server, but message shown, which shows as itself.
func (r *reader) withServerDrafts(ds []ownDraft, msgs []core.MessageSummary, shown int64) []ownDraft {
	out := slices.Clone(ds)
	for _, m := range msgs {
		if m.ID != shown && r.inServerDrafts(m) {
			out = append(out, ownDraft{id: m.ID, server: true, folder: m.FolderID, preview: m.Snippet, at: m.Date})
		}
	}
	return sortDrafts(out)
}

func sortDrafts(ds []ownDraft) []ownDraft {
	return slices.SortedStableFunc(slices.Values(ds), func(a, b ownDraft) int { return a.at.Compare(b.at) })
}

// draftEdge is the dashed edge that sets a draft apart from the mail around
// it, in the color of its mark in the list. It goes on an outlined box.
func draftEdge(t theme.Tokens) s.Attr {
	return s.Of(s.BorderColor(t.Attention), s.BorderStyle(s.Dashed))
}

func draftBadge() {
	kit.BadgeWith(i18n.T("reader.draft"), kit.BadgeOpts{Tone: kit.BadgeWarning, Icon: "square-pen"}).Style(s.NoShrink(true))
}

func editDraftButton(edit func()) {
	kit.Button(i18n.T("reader.edit_draft"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeXs}).Style(s.NoShrink(true)).OnClick(live.H(edit))
}

func discardDraftButton(discard func()) ui.Element {
	return kit.IconButton("trash-2", i18n.T("reader.draft.discard"), kit.ButtonOpts{Variant: kit.Ghost, Size: kit.SizeXs}).Style(s.NoShrink(true)).OnClick(live.H(discard))
}

// askDiscard asks before draft id, kept nowhere but here, is deleted for good.
func (r *reader) askDiscard(id int64) { r.discardAsk, r.discardDlg = id, true }

func (r *reader) discardDialog() {
	id := r.discardAsk
	kit.Dialog(live.Sig(&r.discardDlg), i18n.T("reader.draft.discard.title"),
		kit.DialogOpts{Size: kit.DialogSm, Alert: true, Desc: i18n.T("reader.draft.discard.desc"), Close: i18n.T("common.close")}, nil, func() {
			kit.Button(i18n.T("common.cancel"), kit.ButtonOpts{Variant: kit.Outline}).OnClick(live.H(func() { r.discardDlg = false }))
			kit.Button(i18n.T("outbox.discard"), kit.ButtonOpts{Variant: kit.Ghost, Tone: kit.ToneDanger}).OnClick(live.H(func() {
				r.discardDlg = false
				r.p.deleteDraft(id)
			}))
		})
}

// discardServerDraft moves m, a draft in the server's Drafts folder, to Trash,
// where it can be taken back: no need to ask.
// It moves m alone whatever the list shows: in Trash, the list's own delete
// is a permanent one.
func (p *mailPage) discardServerDraft(m core.MessageSummary) { p.discardOnServer(m.ID, m.FolderID) }

func (p *mailPage) discardOnServer(id, folder int64) {
	a, acc := p.a, p.accountOf(folder)
	if why := a.unsupported(acc, core.ActionFeatures["delete"]); why != "" {
		a.toastAs(kit.ToastWarning, why)
		return
	}
	a.writes.Chain(fmt.Sprintf("account:%d", acc), func(ctx context.Context) error { return a.svc.Delete(ctx, []int64{id}) }, func(err error) {
		if err != nil {
			a.toastErr(err)
			return
		}
		p.discarded = maps.Clone(p.discarded)
		if p.discarded == nil {
			p.discarded = map[int64]bool{}
		}
		p.discarded[id] = true
		p.reload()
		p.reader.sync(true)
	})
}

// discardedDraft reports whether m is a draft thrown in Trash. Its
// conversation leaves it out: there it would look like mail that was sent.
func (p *mailPage) discardedDraft(m core.MessageSummary) bool {
	return (p.discarded[m.ID] || slices.Contains(m.Flags, `\Draft`)) && len(m.FolderIDs) > 0 && !slices.ContainsFunc(m.FolderIDs, func(id int64) bool {
		f, ok := p.folder(id)
		return !ok || f.Role != "trash"
	})
}

// ownDraftCards are the user's own drafts after the thread's messages, where
// the reply will come. A click opens one in its compose window.
func (r *reader) ownDraftCards() {
	live.On(func() string { return fmt.Sprint(r.ownDrafts, r.p.a.readerMaxWidth()) }, func(string) {
		for _, d := range r.ownDrafts {
			r.ownDraftCard(d)
		}
	})
}

func (r *reader) ownDraftCard(d ownDraft) {
	c := ui.Current()
	t, th := theme.Of(), ui.Untrack(c.Theme)
	open, discard := func() { r.p.a.OpenDraft(d.id) }, func() { r.askDiscard(d.id) }
	if d.server {
		open, discard = func() { r.p.a.openServerDraft(d.id) }, func() { r.p.discardOnServer(d.id, d.folder) }
	}
	box := r.column()
	r.revealAt(d.card(), box)
	box.Children(func() {
		paperButton(open).Style(s.AlignSelf(s.Stretch), s.Height(th.Space(11)), s.Gap(th.Space(2.5)), s.Padding(0, th.Space(3)), draftEdge(t)).
			ContextMenu(func(m *ui.Menu) {
				m.Item(i18n.T("reader.edit_draft")).OnClick(live.H(open))
				m.Item(i18n.T("reader.draft.discard")).OnClick(live.H(discard))
			}).Children(func() {
			draftBadge()
			ui.Text(d.preview).Style(s.TextColor(t.Muted), s.SingleLine(true), s.Grow(1), s.Shrink(1))
			editDraftButton(open)
			discardDraftButton(discard)
			kit.Text(listTime(r.p.a.clock.Now(), d.at), t.Text.Xs).Style(s.TextColor(t.Muted), s.NoShrink(true))
		})
	})
}

// newestDraft is the card to scroll to for the thread's draft: a message kept
// in Drafts on the server, or one of ownDrafts (card); 0 for none.
func (r *reader) newestDraft() int64 {
	if ds := r.withServerDrafts(r.ownDrafts, r.msgs, 0); len(ds) > 0 {
		return ds[len(ds)-1].card()
	}
	return 0
}

// programReplyRow heads the reply bar while a program's reply waits.
func (r *reader) programReplyRow() {
	c := ui.Current()
	pr := r.programReply
	if pr.id == 0 {
		return
	}
	t, th := theme.Of(), ui.Untrack(c.Theme)
	kit.Block(ui.Row(), kit.ToneInfo).Style(s.Align(s.Center)).Style(s.Gap(th.Space(2))).Style(s.Padding(th.Space(1), th.Space(1), th.Space(1), th.Space(3))).Children(func() {
		ui.Icon(icons.Get("square-pen")).Style(s.Width(theme.IconSm), s.Height(theme.IconSm))
		kit.Text(i18n.Tf("reader.program_reply", pr.preview), t.Text.Sm).Style(s.SingleLine(true)).Style(s.Grow(1)).Style(s.Shrink(1))
		kit.Button(i18n.T("reader.program_reply_open"), kit.ButtonOpts{Variant: kit.Outline, Size: kit.SizeSm, Tone: kit.ToneInfo}).Style(s.NoShrink(true)).
			OnClick(func() { defer live.Bump(); r.p.a.OpenDraft(pr.id) })
		discardDraftButton(func() { r.askDiscard(pr.id) })
	})
}
