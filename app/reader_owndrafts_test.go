package app

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
)

// Every draft that marks a conversation in the list shows in it: the user's
// own reply as a card that opens it, gone with the draft.
func TestOwnDraftShowsInItsThread(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc, bg := accs[0], context.Background()
	h.env.Deliver(t, acc.ID, "INBOX", coretest.Msg("bob@example.com", acc.Email, "Question", "can you come on Friday?"))
	h.waitMail("the delivered mail", func() bool { return h.tt.HasText("Question") })
	page, err := h.env.Svc.ListMessages(bg, core.View{Unified: "inbox"}, "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("inbox %+v, %v", page.Items, err)
	}
	h.click("Question")
	h.see("can you come on Friday?")
	if h.tt.HasText(i18n.T("reader.edit_draft")) {
		t.Fatal("a conversation without a draft shows one")
	}
	d, err := h.env.Svc.NewDraft(bg, acc.ID, "reply", page.Items[0].ID)
	if err == nil {
		d.HTML = "<p>I will be there.</p>"
		d, err = h.env.Svc.SaveDraft(bg, d)
	}
	if err != nil {
		t.Fatal(err)
	}
	h.waitMail("the draft's card", func() bool { return h.tt.HasText(i18n.T("reader.edit_draft")) })
	if ds := h.app.mail.reader.ownDrafts; len(ds) != 1 || strings.Contains(ds[0].preview, "can you come") {
		t.Fatalf("the card quotes the mail it answers: %+v", ds)
	}
	d.HTML = "<p>On second thought, no.</p>"
	if d, err = h.env.Svc.SaveDraft(bg, d); err == nil {
		err = h.env.Svc.FlushServerDraft(bg, d.ID) // as its window does, closing
	}
	if err != nil {
		t.Fatal(err)
	}
	h.waitMail("what was typed", func() bool { return h.tt.HasText("On second thought, no.") })
	h.click(i18n.T("reader.edit_draft"))
	h.until("its compose window", func() bool { return h.opens(d.ID) == 1 })
	h.click(i18n.T("reader.draft.discard"))
	h.see(i18n.T("reader.draft.discard.title"))
	h.click(i18n.T("common.cancel"))
	if _, err := h.env.Svc.GetDraft(bg, d.ID); err != nil {
		t.Fatalf("cancelled, the draft is gone: %v", err)
	}
	h.click(i18n.T("reader.draft.discard"))
	h.click(i18n.T("outbox.discard"))
	h.waitMail("the card gone", func() bool { return !h.tt.HasText(i18n.T("reader.edit_draft")) })
}

// A draft kept on the server is marked as one and never folds away into the
// thread's history, however old.
func TestServerDraftStaysInSight(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	if err := h.env.IMAP(acc.ID).User.Create("Drafts", nil); err != nil {
		t.Fatal(err)
	}
	reply := func(n int, from, to string) []byte {
		raw := fmt.Sprintf("Message-ID: <m%d@example.com>\r\nFrom: %s\r\nTo: %s\r\nSubject: Plan\r\nDate: Mon, 0%d Jun 2026 10:00:00 +0000\r\n", n, from, to, n)
		if n > 1 {
			raw += fmt.Sprintf("In-Reply-To: <m%d@example.com>\r\nReferences: <m1@example.com>\r\n", n-1)
		}
		return []byte(raw + fmt.Sprintf("\r\nbody number %d\r\n", n))
	}
	const bob = "bob@example.com"
	for n := 1; n <= 9; n++ {
		folder, raw, o := "INBOX", reply(n, bob, acc.Email), imap.AppendOptions{Time: time.Date(2026, 6, n, 10, 0, 0, 0, time.UTC)}
		if n == 3 {
			folder, raw, o.Flags = "Drafts", reply(n, acc.Email, bob), []imap.Flag{imap.FlagDraft, imap.FlagSeen}
		}
		if _, err := h.env.IMAP(acc.ID).User.Append(folder, bytes.NewReader(raw), &o); err != nil {
			t.Fatal(err)
		}
	}
	h.syncNow(acc)
	h.waitMail("the thread", func() bool { return len(h.items()) == 1 && h.items()[0].Count == 9 })
	h.click("Plan")
	h.see("body number 9")
	h.until("the draft in sight, the rest folded", func() bool {
		h.tt.Frame()
		return h.tt.HasText("body number 3") && h.tt.HasText(i18n.T("reader.edit_draft")) && !h.tt.HasText("body number 2")
	})
	h.click(i18n.T("reader.draft.discard"))
	h.waitMail("the draft in Trash, the rest left", func() bool {
		return !h.tt.HasText(i18n.T("reader.edit_draft")) && len(h.app.mail.reader.msgs) == 8 && h.mailboxCount(acc, "Drafts") == 0 && h.mailboxCount(acc, "Trash") == 1
	})
}

func (h *harness) mailboxCount(acc core.Account, folder string) int {
	h.t.Helper()
	d, err := h.env.IMAP(acc.ID).User.Status(folder, &imap.StatusOptions{NumMessages: true})
	if err != nil {
		h.t.Fatal(err)
	}
	return int(*d.NumMessages)
}

// Rows are a hairline apart; the last before a heading or the end has none below.
func TestLinkRows(t *testing.T) {
	lines := []mailLine{{key: "h", e: listEntry{head: "Today"}}, {key: "a"}, {key: "b"}, {key: "g", e: listEntry{group: "Late"}}, {key: "c"}}
	linkRows(lines)
	for i, want := range []string{"", "b", "", "", ""} {
		if got := lines[i].it.below; got != want {
			t.Errorf("below %s: %q, want %q", lines[i].key, got, want)
		}
	}
}

// draftedThread is a mail and, in the server's Drafts folder, a reply to it
// that no flag calls a draft, with the conversation's other mail in Trash.
func draftedThread(t *testing.T, h *harness, acc core.Account) {
	t.Helper()
	if err := h.env.IMAP(acc.ID).User.Create("Drafts", nil); err != nil {
		t.Fatal(err)
	}
	for i, folder := range []string{"INBOX", "Trash", "Drafts"} {
		raw := fmt.Sprintf("Message-ID: <m%d@example.com>\r\nFrom: bob@example.com\r\nTo: %s\r\nSubject: Plan\r\nDate: Mon, 0%d Jun 2026 10:00:00 +0000\r\n", i, acc.Email, i+1)
		if i > 0 {
			raw += "In-Reply-To: <m0@example.com>\r\nReferences: <m0@example.com>\r\n"
		}
		h.put(acc, folder, []byte(raw+fmt.Sprintf("\r\nbody number %d\r\n", i)))
	}
	h.syncNow(acc)
}

// From the Trash folder too, Discard moves the draft, and only it, to Trash.
func TestDiscardServerDraftFromTrash(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc := accs[0]
	draftedThread(t, h, acc)
	h.waitMail("the thread", func() bool { return len(h.items()) == 1 })
	trash := h.app.mail.roleFolder(acc.ID, "trash")
	if trash.ID == 0 {
		t.Fatal("no Trash folder")
	}
	h.app.navigate(Route{Page: PageMail, View: core.View{FolderID: trash.ID}})
	h.waitMail("Trash", func() bool { return h.app.mail.currentFolderRole() == "trash" && len(h.items()) == 1 })
	h.click("Plan")
	h.waitMail("the draft", func() bool { return h.tt.HasText(i18n.T("reader.edit_draft")) })
	h.click(i18n.T("reader.draft.discard"))
	h.waitMail("the draft in Trash", func() bool {
		return h.mailboxCount(acc, "Drafts") == 0 && h.mailboxCount(acc, "Trash") == 2 && h.mailboxCount(acc, "INBOX") == 1
	})
	if h.app.mail.purgeAsk {
		t.Fatal("discarding a draft asks to delete mail for good")
	}
}

// A draft no flag calls one does not stay behind as mail once discarded.
func TestDiscardUnflaggedServerDraft(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	draftedThread(t, h, accs[0])
	h.waitMail("the thread", func() bool { return len(h.items()) == 1 })
	h.click("Plan")
	h.waitMail("the draft", func() bool { return h.tt.HasText(i18n.T("reader.edit_draft")) })
	n := len(h.app.mail.reader.msgs)
	h.click(i18n.T("reader.draft.discard"))
	h.waitMail("the draft gone", func() bool { return len(h.app.mail.reader.msgs) == n-1 })
}

// With conversations off, every marked row shows the thread's drafts: own
// ones whichever message they answer, and those on the server.
func TestDraftsShowInSingleMessage(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc, bg := accs[0], context.Background()
	st, err := h.env.Svc.GetSettings(bg)
	if err == nil {
		st.ThreadView = false
		_, err = h.env.Svc.SetSettings(bg, st)
	}
	if err != nil {
		t.Fatal(err)
	}
	draftedThread(t, h, acc)
	h.put(acc, "INBOX", []byte("Message-ID: <m9@example.com>\r\nFrom: bob@example.com\r\nTo: alice@example.com\r\nSubject: Re: Plan\r\nIn-Reply-To: <m0@example.com>\r\nReferences: <m0@example.com>\r\nDate: Tue, 09 Jun 2026 10:00:00 +0000\r\n\r\nthe newer mail\r\n"))
	h.syncNow(acc)
	h.waitMail("both rows", func() bool { return len(h.items()) == 2 })
	older := h.items()[1].Msg.ID
	if _, err := h.env.Svc.NewDraft(bg, acc.ID, "reply", older); err != nil {
		t.Fatal(err)
	}
	h.click("Re: Plan")
	h.waitMail("both drafts beside the newer mail", func() bool {
		r := h.app.mail.reader
		return len(r.msgs) == 1 && r.msgs[0].ID != older && len(r.ownDrafts) == 2
	})
}
