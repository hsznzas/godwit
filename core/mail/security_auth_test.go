package mail

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const (
	workspaceMail = "mx.google.com; dkim=pass header.i=@acme-com.20230601.gappssmtp.com; spf=none smtp.mailfrom=sara@acme.com; dmarc=fail (p=NONE) header.from=acme.com"
	forgedMail    = "mx.google.com; dkim=pass header.i=@evil-com.20230601.gappssmtp.com; spf=none smtp.mailfrom=x@evil.com; dmarc=fail (p=NONE) header.from=acme.com"
	unsignedMail  = "mx.google.com; spf=softfail smtp.mailfrom=sara@acme.com; dmarc=fail (p=NONE) header.from=acme.com"
)

// A company on Google Workspace that never set up its own DKIM key is signed
// by Google under a name of Google's: no forgery, and no verified badge.
func TestWorkspaceSignatureIsNotForgery(t *testing.T) {
	for name, c := range map[string]struct {
		from, auth string
		want       SecurityStatus
	}{
		"its own Workspace":          {"Sara <sara@acme.com>", workspaceMail, SecurityNeutral},
		"another's Workspace":        {"Sara <sara@acme.com>", forgedMail, SecurityFraud},
		"no signature":               {"Sara <sara@acme.com>", unsignedMail, SecurityFraud},
		"its signature did not pass": {"Sara <sara@acme.com>", "mx.google.com; dkim=fail header.i=@acme-com.20230601.gappssmtp.com; dmarc=fail header.from=acme.com", SecurityFraud},
		"a name two domains share":   {"Sara <sara@mail.acme.com>", "mx.google.com; dkim=pass header.i=@mail-acme-com.20230601.gappssmtp.com; dmarc=fail header.from=mail.acme.com", SecurityFraud},
		"a dash in the domain":       {"Sara <sara@my-acme.com>", "mx.google.com; dkim=pass header.i=@my-acme-com.20230601.gappssmtp.com; dmarc=fail header.from=my-acme.com", SecurityFraud},
		"a look-alike of the signer": {"Sara <sara@acme.com>", "mx.google.com; dkim=pass header.i=@acme-com.20230601.gappssmtp.com.evil.com; dmarc=fail header.from=acme.com", SecurityFraud},
		"a brand's name":             {"PayPal <pay@acme.com>", workspaceMail, SecurityNeedsReview},
	} {
		assert.Equal(t, c.want, EvaluateSecurity(c.from, c.auth).Status, name)
	}
	assert.False(t, NeedsDKIMVerification("Sara <sara@acme.com>", workspaceMail, true), "nothing more to learn from the original")
}

// Trust covers the mail that shows what the trusted one did, and no forgery.
func TestTrustedBy(t *testing.T) {
	const relay = "mx.google.com; dkim=pass header.i=@relay.example; dmarc=fail header.from=my-acme.com"
	seen := EvaluateSecurity("Sara <Sara@my-acme.com>", relay)
	require.Equal(t, SecurityFraud, seen.Status)
	sender, domain := CanTrust(seen)
	assert.True(t, sender && domain)

	trusted := map[string]string{seen.Address: seen.Evidence}
	assert.Equal(t, []string{"sara@my-acme.com"}, TrustedBy(trusted, seen))
	covers := func(trusted map[string]string, from, auth string) bool {
		return len(TrustedBy(trusted, EvaluateSecurity(from, auth))) > 0
	}
	assert.False(t, covers(trusted, "omar@my-acme.com", relay), "a colleague, when only she is trusted")
	assert.False(t, covers(trusted, "sara@my-acme.com", "mx.google.com; dkim=pass header.i=@evil.example; dmarc=fail header.from=my-acme.com"), "forged through another server")
	assert.False(t, covers(trusted, "sara@my-acme.com", "mx.google.com; dkim=none; dmarc=fail header.from=my-acme.com"), "forged with no signature")
	assert.False(t, covers(trusted, "sara@my-acme.com", ""), "nothing checked")
	assert.True(t, covers(trusted, "sara@my-acme.com", "mx.google.com; dkim=pass header.i=@my-acme.com; dmarc=pass header.from=my-acme.com"), "signed properly later")

	assert.Empty(t, TrustedBy(map[string]string{"@gmail.com": "aligned"}, EvaluateSecurity("x@gmail.com", "mx.google.com; dkim=pass header.i=@gmail.com; dmarc=pass header.from=gmail.com")), "a public service, whoever put it there")

	everyone := map[string]string{TrustDomainKey("my-acme.com"): seen.Evidence}
	assert.True(t, covers(everyone, "omar@my-acme.com", relay))
	assert.False(t, covers(everyone, "omar@sub.my-acme.com", relay))
}

func TestCanTrust(t *testing.T) {
	for name, c := range map[string]struct {
		from, auth     string
		sender, domain bool
	}{
		"signed by someone":     {"a@acme.com", forgedMail, true, true},
		"recognized by nothing": {"a@acme.com", unsignedMail, false, false},
		"a mailing list":        {"a@acme.com", "mx.google.com; dkim=pass header.i=@googlegroups.com; dmarc=fail header.from=acme.com", false, false},
		"a sending service":     {"a@acme.com", "mx.google.com; dkim=pass header.i=@us-east-1.amazonses.com; dmarc=fail header.from=acme.com", false, false},
		"Apple's relay":         {"x_at_shop_example_a_b@privaterelay.appleid.com", "mx.google.com; dkim=pass header.i=@privaterelay.appleid.com; dmarc=pass header.from=privaterelay.appleid.com", true, false},
		"never checked":         {"a@acme.com", "", true, false},
		"a public mail service": {"a@gmail.com", "mx.google.com; dkim=pass header.i=@relay.example; dmarc=fail header.from=gmail.com", true, false},
		"no address":            {"nobody", forgedMail, false, false},
	} {
		sender, domain := CanTrust(EvaluateSecurity(c.from, c.auth))
		assert.Equal(t, [2]bool{c.sender, c.domain}, [2]bool{sender, domain}, name)
	}
}
