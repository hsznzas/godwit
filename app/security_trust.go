package app

import (
	"maps"
	"slices"
	"strings"

	"github.com/egoist/mygo/ui"

	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
	"github.com/godwit-email/godwit/internal/kit"
	"github.com/godwit-email/godwit/internal/live"
)

// trustItems are the menu items that trust the sender of a mail with a
// warning, or everyone at its domain, for all their mail, and the ones that
// take that back.
func (p *mailPage) trustItems(m *ui.Menu, sec gomail.SecurityReport) {
	item := func(label, icon string, do func()) {
		m.Item(label).Icon(menuIcon(icon)).OnClick(live.H(do))
	}
	keys := gomail.TrustedBy(p.a.settings.TrustedSenders, sec)
	for _, key := range keys {
		item(i18n.Tf("mail.security.untrust", trustName(key)), "refresh-cw", func() { p.setTrust(key, "") })
	}
	flagged := sec.Status == gomail.SecurityFraud || sec.Status == gomail.SecurityNeedsReview || gomail.IsManualSecurity(sec.Reason)
	sender, domain := gomail.CanTrust(sec)
	if len(keys) == 0 && flagged && sender {
		item(i18n.Tf("mail.security.trust", sec.Address), "circle-check", func() { p.setTrust(sec.Address, sec.Evidence) })
		if domain {
			key := gomail.TrustDomainKey(sec.ActualDomain)
			item(i18n.Tf("mail.security.trust_domain", trustName(key)), "shield-check", func() { p.setTrust(key, sec.Evidence) })
		}
	} else if len(keys) == 0 {
		return
	}
	m.Separator()
}

// trustName is a trusted sender's key as the user reads it: a domain without its @.
func trustName(key string) string { return strings.TrimPrefix(key, "@") }

// setTrust trusts key (an address or gomail.TrustDomainKey) on evidence, or
// with none no longer. The scanner then gives all its mail its new verdict;
// the mail on screen shows it at once.
func (p *mailPage) setTrust(key string, evidence string) {
	st := p.a.settings
	trusted := maps.Clone(st.TrustedSenders)
	if trusted == nil {
		trusted = map[string]string{}
	}
	said := "mail.security.untrusted"
	if evidence == "" {
		delete(trusted, key)
	} else {
		trusted[key] = evidence
		said = "mail.security.trusted"
	}
	st.TrustedSenders = trusted
	p.a.changeSettings(st)
	if evidence != "" {
		p.showTrusted(trusted)
	}
	p.a.toast(i18n.Tf(said, trustName(key)))
}

// showTrusted takes the warnings trusted covers off the mail on screen.
func (p *mailPage) showTrusted(trusted map[string]string) {
	settle := func(sec *gomail.SecurityReport) {
		if (sec.Status == gomail.SecurityFraud || sec.Status == gomail.SecurityNeedsReview) && !gomail.IsManualSecurity(sec.Reason) && len(gomail.TrustedBy(trusted, *sec)) > 0 {
			sec.Status, sec.Reason, sec.WarningKind = gomail.SecurityNeutral, gomail.ReasonTrusted, gomail.WarnNone
		}
	}
	for i := range p.items {
		settle(&p.items[i].Security)
	}
	if p.reader == nil {
		return
	}
	for i := range p.reader.msgs {
		settle(&p.reader.msgs[i].Security)
	}
	for _, b := range p.reader.bodies {
		if b != nil {
			settle(&b.msg.Security)
		}
	}
}

// trustedSendersView lists who the user trusts, to take one off.
func (p *settingsPage) trustedSendersView() {
	var rows []func()
	for _, key := range slices.Sorted(maps.Keys(p.st.TrustedSenders)) {
		help := ""
		if strings.HasPrefix(key, "@") {
			help = i18n.T("settings.security.trusted.domain")
		}
		rows = append(rows, func() {
			settingRow(trustName(key), help, func() ui.Element {
				return settingButton(i18n.T("settings.security.trusted.remove"), kit.Outline, false).
					Label(i18n.Tf("mail.security.untrust", trustName(key))).OnClick(live.H(func() {
					next := maps.Clone(p.st.TrustedSenders)
					delete(next, key)
					p.st.TrustedSenders = next
				}))
			})
		})
	}
	if len(rows) > 0 {
		settingsSection(i18n.T("settings.security.trusted"), i18n.T("settings.security.trusted.help"), rows...)
	}
}
