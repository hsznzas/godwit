package mail

import (
	"cmp"
	"regexp"
	"slices"
	"strings"

	"github.com/emersion/go-msgauth/authres"
)

// authChecks is what the receiving service's Authentication-Results say of a
// mail from domain. A pass or fail counts only when it is about that domain.
type authChecks struct {
	dkimPass, spfPass, dmarcPass bool
	dkimFail, spfFail, dmarcFail bool
	workspacePass                bool     // Google signed it for the domain's own Workspace (workspaceSigner)
	signers                      []string // the domains whose DKIM signature passed and tells who sent it (signerKey)
}

// readAuthChecks parses authResults (RFC 8601); one that does not parse says nothing.
func readAuthChecks(domain, authResults string) authChecks {
	var a authChecks
	if authResults == "" {
		return a
	}
	authservID, results, err := parseSecurityAuthenticationResults(authResults)
	if err != nil || strings.TrimSpace(authservID) == "" {
		return a
	}
	for _, res := range results {
		switch r := res.(type) {
		case *authres.DMARCResult:
			of, aligned := alignedDomain(r.From, domain)
			a.dmarcPass = a.dmarcPass || aligned && r.Value == authres.ResultPass
			a.dmarcFail = a.dmarcFail || (aligned || of == "") && r.Value == authres.ResultFail
		case *authres.DKIMResult:
			of, aligned := alignedDomain(cmp.Or(r.Domain, r.Identifier), domain)
			a.dkimPass = a.dkimPass || aligned && r.Value == authres.ResultPass
			a.dkimFail = a.dkimFail || (aligned || of == "") && r.Value == authres.ResultFail
			if r.Value == authres.ResultPass && of != "" {
				a.workspacePass = a.workspacePass || workspaceSigner(of, domain)
				if !sharedSigner(of) {
					a.signers = append(a.signers, signerKey(of))
				}
			}
		case *authres.SPFResult:
			of, aligned := alignedDomain(cmp.Or(r.From, r.Helo), domain)
			a.spfPass = a.spfPass || aligned && r.Value == authres.ResultPass
			a.spfFail = a.spfFail || (aligned || of == "") && (r.Value == authres.ResultFail || r.Value == authres.ResultHardFail)
		}
	}
	return a
}

// alignedDomain is the domain of a result's identity (an address or a
// domain), and whether it is domain, above it or below it.
func alignedDomain(identity, domain string) (of string, aligned bool) {
	of = strings.ToLower(strings.TrimSpace(identity))
	of = of[strings.LastIndex(of, "@")+1:]
	return of, of != "" && (of == domain || strings.HasSuffix(domain, "."+of) || strings.HasSuffix(of, "."+domain))
}

// Google Workspace signs the mail of a domain with no DKIM key of its own as
// "<domain, its dots as dashes>.<key date>.gappssmtp.com".
var gappsSigner = regexp.MustCompile(`^([a-z0-9-]+)\.\d+\.gappssmtp\.com$`)

// workspaceSigner reports whether signer is Google's for domain's own
// Workspace: only Google holds the key, and it signs so only what an account
// of that Workspace sent. Such mail fails DMARC, because the name differs,
// and is no forgery. Dashes for dots are ambiguous ("a-b.com", "a.b.com"), so
// only a domain that nothing else can be written as counts.
func workspaceSigner(signer, domain string) bool {
	m := gappsSigner.FindStringSubmatch(signer)
	return m != nil && strings.Count(domain, ".") == 1 && !strings.Contains(domain, "-") && m[1] == strings.ReplaceAll(domain, ".", "-")
}

// sharedSigners sign mail for anyone who has an account with them: mailing
// lists, sending services and forwarding.
var sharedSigners = []string{
	"googlegroups.com", "groups.io", "amazonses.com", "sendgrid.net", "sendgrid.info", "mailgun.org", "mailgun.net",
	"mcsv.net", "mcdlv.net", "rsgsv.net", "mailchimpapp.net", "mandrillapp.com", "sparkpostmail.com", "mtasv.net",
	"mailjet.com", "sendinblue.com", "brevosend.com", "resend.dev", "hubspotemail.net", "zendesk.com",
	"salesforce.com", "exacttarget.com", "constantcontact.com", "cmail19.com", "cmail20.com", AppleRelayDomain,
}

// sharedSigner reports whether a signature by signer says nothing about who
// sent a mail: a stranger can get the same one.
func sharedSigner(signer string) bool {
	return IsFreemail(signer) || slices.ContainsFunc(sharedSigners, func(d string) bool {
		return signer == d || strings.HasSuffix(signer, "."+d)
	})
}

// signerKey is a signing domain without the date of Google's key, which changes.
func signerKey(signer string) string {
	if m := gappsSigner.FindStringSubmatch(signer); m != nil {
		return m[1] + ".gappssmtp.com"
	}
	return signer
}

// What a mail is recognized by (SecurityReport.Evidence) beside its signers.
const (
	evidenceAligned   = "aligned"   // DMARC, DKIM or SPF passed for the sender's own domain
	evidenceUnchecked = "unchecked" // the receiving service recorded no checks
)

// evidence is what a later mail from the same sender must show to be
// recognized as theirs, words with spaces between. It is empty for a mail
// whose checks passed for nobody in particular: anyone could have sent it.
func (a authChecks) evidence(authResults string) string {
	switch {
	case a.dmarcPass || a.dkimPass || a.spfPass && !a.dmarcFail:
		return evidenceAligned
	case len(a.signers) > 0:
		return strings.Join(slices.Compact(slices.Sorted(slices.Values(a.signers))), " ")
	case strings.TrimSpace(authResults) == "":
		return evidenceUnchecked
	}
	return ""
}

// ReasonTrusted is the security_reason of a mail whose warning the user's
// trust in its sender (Trusted) took away.
const ReasonTrusted = "trusted_sender"

// TrustDomainKey is the key a whole domain is trusted under; an address is its own.
func TrustDomainKey(domain string) string { return "@" + domain }

// oneOwner reports whether everyone at domain belongs together: not so at a
// public mail service or a forwarding one.
func oneOwner(domain string) bool { return domain != AppleRelayDomain && !IsFreemail(domain) }

// CanTrust reports whether the user can trust a report's sender, and
// everyone at its domain, for mail to come: there must be something to
// recognize them by, and the domain must be one owner's.
func CanTrust(rep SecurityReport) (sender, domain bool) {
	sender = rep.Address != "" && rep.Evidence != ""
	return sender, sender && oneOwner(rep.ActualDomain) && rep.Evidence != evidenceUnchecked
}

// TrustedBy is the keys of trusted, the user's trusted senders each with the
// evidence it was trusted on, that cover a report's sender. A mail that shows
// other evidence is not covered: a forged one keeps its warning.
func TrustedBy(trusted map[string]string, rep SecurityReport) []string {
	var keys []string
	if rep.Address == "" {
		return nil
	}
	candidates := []string{rep.Address}
	if oneOwner(rep.ActualDomain) {
		candidates = append(candidates, TrustDomainKey(rep.ActualDomain))
	}
	for _, key := range candidates {
		on, ok := trusted[key]
		if ok && slices.ContainsFunc(strings.Fields(rep.Evidence), func(e string) bool {
			return e == evidenceAligned || slices.Contains(strings.Fields(on), e)
		}) {
			keys = append(keys, key)
		}
	}
	return keys
}
