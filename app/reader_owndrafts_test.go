package app

import (
	"bytes"
	"context"
	"fmt"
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
