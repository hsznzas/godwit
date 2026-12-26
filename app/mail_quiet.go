package app

import (
	"maps"
	"regexp"
	"slices"

	"github.com/godwit-email/godwit/core"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/internal/i18n"
)

// quietLabels are the built-in labels of mail nobody waits for. Any other
// label, one the user described above all, keeps its row at full size.
var quietLabels = []string{"newsletter", "notice", "order"}

// pressing is a subject that asks for something soon, or a sign-in code:
// automatic, yet not to be missed.
var pressing = regexp.MustCompile(`(?i)action (?:is )?(?:required|needed)|urgent|suspen|deactivat|terminat|shut ?down|expir(?:es|ing|ed)|fail(?:ed|ure)|` +
	`(?:verification|security|sign-?in|login|one-time) (?:pass)?code|passcode|\bOTP\b|عاجل|تعليق|ايقاف|إيقاف|رمز|验证码|驗證碼`)

// payment reports whether a row is about a payment: never quiet.
func (p *mailPage) payment(it mailItem) bool {
	return core.IsPaymentMail(it.Msg.From, it.Subject, it.Snippet) || slices.Contains(p.labelSlugs(it), "bill")
}

func (p *mailPage) labelSlugs(it mailItem) []string {
	var out []string
	for _, al := range it.Labels {
		if l, ok := p.a.label(al.LabelID); ok {
			out = append(out, l.Slug)
		}
	}
	return out
}

// quietRows reports whether the list shown makes quiet rows at all: an inbox does.
func (p *mailPage) quietRows() bool {
	return !p.a.settings.QuietRowsOff && !p.searched && p.currentFolderRole() == "inbox"
}

// canQuiet reports whether the user may say how it shows: not of a payment,
// a starred mail or one with a reply date, which stay at full size.
func (p *mailPage) canQuiet(it mailItem) bool {
	return p.quietRows() && it.Flagged == 0 && it.Deadline == nil && gomail.AddrKey(it.Msg.From) != "" && !p.payment(it)
}

// quiet reports whether a row takes one faded line: the user's word on the
// sender first, then the labels, then whether a machine sent it.
func (p *mailPage) quiet(it mailItem) bool {
	if !p.canQuiet(it) {
		return false
	}
	if quiet, said := p.a.settings.QuietSenders[gomail.AddrKey(it.Msg.From)]; said {
		return quiet
	}
	if gomail.SecurityRank(it.Security.Status) > gomail.SecurityRank(gomail.SecurityVerified) || pressing.MatchString(it.Subject) {
		return false
	}
	if slugs := p.labelSlugs(it); len(slugs) > 0 {
		return !slices.ContainsFunc(slugs, func(s string) bool { return !slices.Contains(quietLabels, s) })
	}
	return it.UnsubMsgID != 0 || core.IsAutomatedSender(it.Msg.From)
}

// quietWhy names the label that made a row quiet, "" for none.
func (p *mailPage) quietWhy(it mailItem) string {
	for _, al := range it.Labels {
		if l, ok := p.a.label(al.LabelID); ok && slices.Contains(quietLabels, l.Slug) {
			return l.Name
		}
	}
	return ""
}

// setQuiet records the user's word on a row's sender, for its mail to come too.
func (p *mailPage) setQuiet(it mailItem, quiet bool) {
	st := p.a.settings
	senders := maps.Clone(st.QuietSenders)
	if senders == nil {
		senders = map[string]bool{}
	}
	senders[gomail.AddrKey(it.Msg.From)] = quiet
	st.QuietSenders = senders
	p.a.changeSettings(st)
	key := "mail.quiet.off"
	if quiet {
		key = "mail.quiet.on"
	}
	p.a.toast(i18n.Tf(key, displayName(it.Msg.From)))
}
