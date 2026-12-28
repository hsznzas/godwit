package app

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/internal/i18n"
)

// above waits for the last place first shows to be before that of second: a
// thread's text may show in the list too, which comes before the reader.
func (h *harness) above(first, second string) {
	h.t.Helper()
	last := func(text string) int {
		i := -1
		for j, s := range h.tt.Texts() {
			if s == text {
				i = j
			}
		}
		return i
	}
	h.waitMail(first+" above "+second, func() bool { return last(first) >= 0 && last(first) < last(second) })
}

// One list of drafts, newest first, whichever of Godwit and the server keeps them.
func TestDraftsAreOneListByTime(t *testing.T) {
	h, _ := draftsHarness(t, "Kept here")
	acc := h.app.accounts[0]
	for subject, at := range map[string]time.Time{"Older elsewhere": time.Now().Add(-time.Hour), "Newer elsewhere": time.Now().Add(time.Hour)} {
		raw := []byte(fmt.Sprintf("Message-ID: <%d@x>\r\nFrom: alice@example.com\r\nTo: Bob <bob@example.com>\r\nSubject: %s\r\nDate: %s\r\n\r\nHello\r\n", at.Unix(), subject, at.Format(time.RFC1123Z)))
		if _, err := h.env.IMAP(acc.ID).User.Append("Drafts", bytes.NewReader(raw), &imap.AppendOptions{Time: at}); err != nil {
			t.Fatal(err)
		}
	}
	h.syncNow(acc)
	h.above("Newer elsewhere", "Kept here")
	h.above("Kept here", "Older elsewhere")
	h.click("Older elsewhere")
	h.until("the server's draft chosen", func() bool { return h.app.mail.serverDraftSel != 0 && h.app.mail.draftSel == 0 })
	h.click("Kept here")
	h.until("Godwit's draft chosen", func() bool { return h.app.mail.serverDraftSel == 0 && h.app.mail.draftSel != 0 })
}

// A draft older than the mail after it stands before it, not at the end.
func TestOwnDraftStandsByItsTime(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	acc, bg := accs[0], context.Background()
	mailAt := func(n int, at time.Time) {
		raw := fmt.Sprintf("Message-ID: <m%d@example.com>\r\nFrom: bob@example.com\r\nTo: %s\r\nSubject: Plan\r\nDate: %s\r\n", n, acc.Email, at.Format(time.RFC1123Z))
		if n > 1 {
			raw += "In-Reply-To: <m1@example.com>\r\nReferences: <m1@example.com>\r\n"
		}
		if _, err := h.env.IMAP(acc.ID).User.Append("INBOX", bytes.NewReader([]byte(raw+fmt.Sprintf("\r\nbody number %d\r\n", n))), &imap.AppendOptions{Time: at}); err != nil {
			t.Fatal(err)
		}
	}
	mailAt(1, time.Now().Add(-time.Hour))
	h.syncNow(acc)
	page, err := h.env.Svc.ListMessages(bg, core.View{Unified: "inbox"}, "", 10)
	if err != nil || len(page.Items) != 1 {
		t.Fatalf("inbox %+v, %v", page.Items, err)
	}
	d, err := h.env.Svc.NewDraft(bg, acc.ID, "reply", page.Items[0].ID)
	if err == nil {
		d.HTML = "<p>I will be there.</p>"
		_, err = h.env.Svc.SaveDraft(bg, d)
	}
	if err != nil {
		t.Fatal(err)
	}
	mailAt(2, time.Now().Add(time.Hour))
	h.syncNow(acc)
	h.waitMail("the thread", func() bool { return h.tt.HasText("Plan") })
	h.click("Plan")
	h.see("body number 2")
	h.above(i18n.T("reader.edit_draft"), "发给 我") // of the open mail 2: its body is a web view
}

// A server's draft reads as one before the page has loaded its folders.
func TestServerDraftIsOneWithoutFolders(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com")
	draftedThread(t, h, accs[0])
	h.waitMail("the thread", func() bool { return h.tt.HasText("Plan") })
	h.click("Plan")
	h.see(i18n.T("reader.edit_draft"))
	r := h.app.mail.reader
	h.post(func() {
		folders := h.app.mail.folders
		h.app.mail.folders = nil
		defer func() { h.app.mail.folders = folders }()
		n := 0
		for _, m := range r.msgs {
			if r.inServerDrafts(m) {
				n++
			}
		}
		if n != 1 {
			t.Errorf("%d drafts without folders, want 1", n)
		}
	})
}
