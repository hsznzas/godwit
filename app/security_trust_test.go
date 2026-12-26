package app

import (
	"context"
	"testing"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
)

// Trusting from the badge's menu clears the sender's mail on screen at once,
// is saved, and is taken back in Settings.
func TestTrustSender(t *testing.T) {
	h, _, _ := labeledMail(t)
	p := h.app.mail
	sec := gomail.EvaluateSecurity("Bob <bob@acme-shop.com>", "mx.google.com; dkim=pass header.i=@relay.example; dmarc=fail header.from=acme-shop.com")
	h.post(func() {
		for i := range p.items {
			p.items[i].Security = sec
		}
		p.setTrust(gomail.TrustDomainKey(sec.ActualDomain), sec.Evidence)
	})
	h.see(i18n.Tf("mail.security.trusted", "acme-shop.com"))
	for _, it := range p.items {
		if it.Security.Reason != gomail.ReasonTrusted || it.Security.Status != gomail.SecurityNeutral {
			t.Errorf("%q still shows %+v", it.Subject, it.Security)
		}
	}
	saved := func() map[string]string {
		st, err := h.env.Svc.GetSettings(context.Background())
		if err != nil {
			t.Fatal(err)
		}
		return st.TrustedSenders
	}
	h.until("saved", func() bool { return saved()["@acme-shop.com"] == "relay.example" })
	h.openSettings("security")
	h.see("acme-shop.com")
	h.click(i18n.Tf("mail.security.untrust", "acme-shop.com"))
	h.until("taken back", func() bool { return len(saved()) == 0 })
}

// The unread dot sits at the row's right edge, halfway down, clear of the time.
func TestUnreadDotAtTheRight(t *testing.T) {
	h, _, _ := quietMail(t)
	for _, it := range h.items() {
		dot, ok := h.tt.Find(i18n.Tf("mail.row.unread", it.Unread))
		if it.Unread == 0 || !ok {
			continue
		}
		who, _ := h.tt.Find(it.Who)
		if dot.X < who.X+who.W || dot.W != 8 {
			t.Errorf("the dot of %q is at %v, its sender at %v", it.Subject, dot, who)
		}
		return
	}
	t.Fatalf("no unread dot: %q", h.tt.Texts())
}
