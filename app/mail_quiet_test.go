package app

import (
	"context"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/coretest"
	"github.com/godwit-email/godwit/internal/i18n"
)

func TestRowTime(t *testing.T) {
	now := time.Date(2026, 12, 26, 13, 30, 0, 0, time.UTC)
	for _, c := range []struct {
		now  time.Time
		ago  time.Duration
		want string
	}{
		{now, -time.Minute, i18n.T("shell.sync.just_now")}, // a clock ahead of ours
		{now, 59 * time.Second, i18n.T("shell.sync.just_now")},
		{now, 27 * time.Minute, i18n.Tf("mail.ago.minutes", 27)},
		{now, time.Hour, i18n.Tf("mail.ago.hours", 1)},
		{now, 12*time.Hour + 5*time.Minute, i18n.Tf("mail.ago.hours", 12)},
		{now, 14 * time.Hour, i18n.T("mail.yesterday")},
		{time.Date(2026, 12, 26, 0, 10, 0, 0, time.UTC), 20 * time.Minute, i18n.Tf("mail.ago.minutes", 20)}, // over midnight
	} {
		if got := rowTime(c.now, c.now.Add(-c.ago)); got != c.want {
			t.Errorf("%v before %v is %q, want %q", c.ago, c.now, got, c.want)
		}
	}
	old := now.AddDate(0, 0, -30)
	if got := rowTime(now, old); got != listTime(now, old) {
		t.Errorf("an old mail shows %q, want its date", got)
	}
}

// quietMail lists four mails: a person's, a newsletter's, a payment from a
// machine and a machine's that asks for something.
func quietMail(t *testing.T) (*harness, core.Account, map[string]mailItem) {
	t.Helper()
	h, accs := mailHarness(t, nil, "alice@example.com")
	for from, subject := range map[string]string{
		"Bob <bob@example.com>":               "Lunch",
		"Weekly <newsletter@shop.example>":    "Ten ideas",
		"Host <noreply@host.example>":         "Your invoice",
		"Cloud <no-reply@cloud.example>":      "Action required: confirm your address",
		"Updates <notifications@app.example>": "Someone followed you",
	} {
		h.put(accs[0], "INBOX", coretest.Msg(from, accs[0].Email, subject, "body"))
	}
	h.syncNow(accs[0])
	h.waitMail("all mail", func() bool { return len(h.items()) == 5 })
	return h, accs[0], quietItems(h)
}

func quietItems(h *harness) map[string]mailItem {
	out := map[string]mailItem{}
	for _, it := range h.items() {
		out[it.Subject] = it
	}
	return out
}

func TestQuietRows(t *testing.T) {
	h, _, items := quietMail(t)
	p := h.app.mail
	for subject, want := range map[string]bool{
		"Lunch": false, "Ten ideas": true, "Your invoice": false,
		"Action required: confirm your address": false, "Someone followed you": true,
	} {
		if got := p.quiet(items[subject]); got != want {
			t.Errorf("%q quiet = %v, want %v", subject, got, want)
		}
	}
	if p.canQuiet(items["Your invoice"]) {
		t.Error("a payment can be made quiet")
	}
	// A label the user would miss keeps its row, even a machine's.
	page, err := h.env.Svc.ListMessages(context.Background(), core.View{Unified: "inbox"}, "", 10)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range page.Items {
		if m.Subject == "Ten ideas" {
			h.autoLabel(m.ID, "otp")
		}
	}
	h.waitMail("the label", func() bool { return len(quietItems(h)["Ten ideas"].Labels) > 0 })
	if p.quiet(quietItems(h)["Ten ideas"]) {
		t.Error("mail with a code is quiet")
	}
	h.setLayout(func(st *core.Settings) { st.QuietRowsOff = true })
	if p.quiet(items["Someone followed you"]) {
		t.Error("quiet rows show while switched off")
	}
}

// The row's button makes a sender quiet from now on, and back; the choice is
// saved, and never reaches a payment of the same sender.
func TestQuietSender(t *testing.T) {
	h, acc, items := quietMail(t)
	p := h.app.mail
	saved := func(want bool) func() bool {
		return func() bool {
			st, err := h.env.Svc.GetSettings(context.Background())
			quiet, said := st.QuietSenders["bob@example.com"]
			return err == nil && said && quiet == want
		}
	}
	h.post(func() { p.setQuiet(items["Lunch"], true) })
	h.until("bob quiet", saved(true))
	if !p.quiet(items["Lunch"]) {
		t.Error("the sender's row stays big")
	}
	h.deliverOne(acc, coretest.Msg("Bob <bob@example.com>", acc.Email, "Payment for lunch", "body"))
	h.waitMail("the payment", func() bool { return quietItems(h)["Payment for lunch"].Subject != "" })
	if p.quiet(quietItems(h)["Payment for lunch"]) {
		t.Error("a quiet sender's payment is quiet")
	}
	h.post(func() { p.setQuiet(items["Lunch"], false) })
	h.until("bob back", saved(false))
}

// Payment rows offer no Quiet; the others offer Star, Archive and Quiet.
func TestRowActions(t *testing.T) {
	h, _, items := quietMail(t)
	p := h.app.mail
	count := func(subject string) int { return len(p.rowActions(items[subject], func() {})) }
	if got := count("Your invoice"); got != 2 {
		t.Errorf("a payment has %d buttons, want Star and Archive", got)
	}
	if got := count("Lunch"); got != 4 {
		t.Errorf("a mail has %d buttons, want Star, Archive, Delete and Quiet", got)
	}
	if got := len(p.rowActions(items["Lunch"], nil)); got != 0 {
		t.Errorf("a row that only shows has %d buttons", got)
	}
	acts := p.rowActions(items["Lunch"], func() {})
	if acts[2].label != i18n.T("mail.action.delete") {
		t.Fatalf("the third button is %q", acts[2].label)
	}
	h.post(acts[2].do)
	h.waitMail("lunch in the Trash", func() bool { return quietItems(h)["Lunch"].Subject == "" })
}
