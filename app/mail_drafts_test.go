package app

import (
	"context"
	"slices"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
)

// A reply being written marks its conversation, lists it under New Drafts, and
// both follow the draft as it is made and deleted.
func TestDraftsInTheList(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc, bg := accs[0], context.Background()
	h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Lunch", "noon?"))
	h.put(acc, "INBOX", coretest.Msg("carol@example.com", acc.Email, "Report", "attached"))
	h.syncNow(acc)
	h.waitMail("the mail", func() bool { return len(h.items()) == 2 })
	mark := i18n.T("mail.row.draft")
	if h.tt.HasText(mark) {
		t.Fatal("a row without a draft is marked")
	}
	h.click(i18n.T("mail.filter.drafts"))
	h.see(i18n.T("mail.no_new_drafts"))
	h.click(i18n.T("mail.filter.all"))
	h.see("Lunch")

	page, err := h.env.Svc.ListMessages(bg, core.View{Unified: "inbox"}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	var id int64
	for _, m := range page.Items {
		if m.Subject == "Lunch" {
			id = m.ID
		}
	}
	d, err := h.env.Svc.NewDraft(bg, acc.ID, "reply", id)
	if err != nil {
		t.Fatal(err)
	}
	h.waitMail("the mark", func() bool { return h.tt.HasText(mark) })
	pen, _ := h.tt.Find(mark)
	dot, _ := h.tt.Find(i18n.Tf("mail.row.unread", 1))
	who, _ := h.tt.Find("bob@example.com")
	if pen.X < who.X+who.W || pen.X > dot.X+dot.W {
		t.Errorf("draft mark at %v, want it by the unread dots at x %v", pen, dot.X)
	}

	h.click(i18n.T("mail.filter.drafts"))
	h.until("only the drafted conversation", func() bool { h.tt.Frame(); return len(h.items()) == 1 && h.items()[0].Subject == "Lunch" })
	if h.tt.HasText("Report") {
		t.Error("a conversation without a draft is listed")
	}
	if all := (&palette{a: h.app}).actions(); slices.ContainsFunc(all, func(it palItem) bool { return it.title == i18n.T("palette.action.mark_all_read") }) {
		t.Error("New Drafts offers to mark the whole inbox as read")
	}
	if err := h.env.Svc.DeleteDraft(bg, d.ID); err != nil {
		t.Fatal(err)
	}
	h.waitMail("the list empties", func() bool { return h.tt.HasText(i18n.T("mail.no_new_drafts")) })
	h.click(i18n.T("mail.filter.all"))
	h.until("all mail again", func() bool { h.tt.Frame(); return len(h.items()) == 2 })
	if h.tt.HasText(mark) {
		t.Error("the mark outlives its draft")
	}
}
