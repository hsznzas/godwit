package app

import (
	"context"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
)

// Taken out of All Inboxes in its settings, an account leaves the list, the
// count and the badge there, and keeps its own inbox.
func TestAccountOutOfAllInboxes(t *testing.T) {
	h, accs := mailHarness(t, nil, "alice@example.com", "work@example.com")
	for _, acc := range accs {
		h.put(acc, "INBOX", coretest.Msg("bob@example.com", acc.Email, "To "+acc.Email, "body"))
		h.syncNow(acc)
	}
	p := h.app.mail
	h.waitMail("both accounts", func() bool { return len(h.items()) == 2 && p.inboxUnread() == 2 })
	named := func() {
		t.Helper()
		for _, it := range h.items() { // each row says whose it is
			if got := p.rowAccount(it); "To "+got != it.Subject {
				t.Errorf("%q is named %q", it.Subject, got)
			}
		}
	}
	named()
	h.setLayout(func(st *core.Settings) { st.ThreadView = false })
	h.waitMail("message rows", func() bool { return len(h.items()) == 2 && !h.items()[0].Thread })
	named()
	h.openSettings(accountRoute(accs[1].ID))
	h.click(i18n.T("settings.unified"))
	h.until("saved", func() bool {
		st, err := h.env.Svc.GetSettings(context.Background())
		return err == nil && st.UnifiedInboxHidden[accs[1].ID]
	})
	h.navigate(Route{Page: PageMail, View: core.View{Unified: "inbox"}})
	h.waitMail("one account", func() bool { return len(h.items()) == 1 && p.inboxUnread() == 1 })
	if got := h.app.inboxTotal(map[int64]int{accs[0].ID: 3, accs[1].ID: 4}); got != 3 {
		t.Errorf("the badge counts %d, want 3", got)
	}
}
