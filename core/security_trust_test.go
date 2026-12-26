package core

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/godwit-email/godwit/core/ai"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
	"github.com/stretchr/testify/require"
)

const (
	relayed   = "mx.google.com; dkim=pass header.i=@relay.example; dmarc=fail header.from=my-acme.com"
	forged    = "mx.google.com; dkim=pass header.i=@evil.example; dmarc=fail header.from=my-acme.com"
	workspace = "mx.google.com; dkim=pass header.i=@acme-com.20230601.gappssmtp.com; dmarc=fail header.from=acme.com"
)

type trustEnv struct {
	*testing.T
	s *Service
}

func (e trustEnv) mail(from, auth, status, reason string) int64 {
	e.Helper()
	id := addMessage(e.T, e.s, "Hi", from, "body", "", time.Now().Unix())
	_, err := e.s.db.Execute(e.Context(), "UPDATE messages SET auth_results = ?, security_status = ?, security_reason = ?, security_scanned_at = 1 WHERE id = ?", auth, status, reason, id)
	require.NoError(e, err)
	return id
}

func (e trustEnv) scan() {
	e.Helper()
	for {
		n, err := e.s.scanSecurityBatch(e.Context())
		require.NoError(e, err)
		if n == 0 {
			return
		}
	}
}

func (e trustEnv) reason(id int64) string {
	e.Helper()
	rows, err := e.s.db.Query(e.Context(), "SELECT security_reason FROM messages WHERE id = ?", id)
	require.NoError(e, err)
	return store.Str(rows.Values[0][0])
}

func (e trustEnv) trust(trusted map[string]string) {
	e.Helper()
	st, err := e.s.GetSettings(e.Context())
	require.NoError(e, err)
	st.TrustedSenders = trusted
	_, err = e.s.SetSettings(e.Context(), st)
	require.NoError(e, err)
	e.scan()
}

// Warnings given before Godwit knew Google's signature are looked at once more.
func TestOldWarningsAreLookedAtAgain(t *testing.T) {
	e := trustEnv{t, newLabelService(t, "", "de")}
	colleague := e.mail("sara@acme.com", workspace, "warning", "auth_failed")
	forgery := e.mail("sara@my-acme.com", forged, "warning", "auth_failed")
	mine := e.mail("omar@acme.com", workspace, "warning", "manual_warning")
	ai := e.mail("deal@shop.example", "", "warning", "ai_fraud")
	e.scan()
	require.Equal(t, "unverified", e.reason(colleague))
	require.Equal(t, "auth_failed", e.reason(forgery))
	require.Equal(t, "manual_warning", e.reason(mine), "the user's own word stays")
	require.Equal(t, "ai_fraud", e.reason(ai), "the content scan's verdict stays")
}

// Trusting a sender, or a domain, clears all their mail; a forged one keeps
// its warning, and trust taken back brings the warnings back.
func TestTrustClearsAllTheirMail(t *testing.T) {
	e := trustEnv{t, newLabelService(t, "", "de")}
	sara1 := e.mail("sara@my-acme.com", relayed, "warning", "auth_failed")
	sara2 := e.mail("Sara <sara@my-acme.com>", relayed, "warning", "auth_failed")
	omar := e.mail("omar@my-acme.com", relayed, "warning", "auth_failed")
	fake := e.mail("sara@my-acme.com", forged, "warning", "auth_failed")
	e.scan()
	require.Equal(t, "auth_failed", e.reason(sara1))

	e.trust(map[string]string{"sara@my-acme.com": "relay.example"})
	require.Equal(t, gomail.ReasonTrusted, e.reason(sara1))
	require.Equal(t, gomail.ReasonTrusted, e.reason(sara2))
	require.Equal(t, "auth_failed", e.reason(omar))
	require.Equal(t, "auth_failed", e.reason(fake), "a forged mail in her name")

	e.trust(map[string]string{gomail.TrustDomainKey("my-acme.com"): "relay.example"})
	require.Equal(t, gomail.ReasonTrusted, e.reason(omar))
	require.Equal(t, "auth_failed", e.reason(fake))
	msg, err := e.s.GetMessage(t.Context(), omar, false)
	require.NoError(t, err)
	require.Equal(t, gomail.SecurityNeutral, msg.Security.Status)
	require.Len(t, gomail.TrustedBy(map[string]string{"@my-acme.com": "relay.example"}, msg.Security), 1, "the menu can take it back")

	e.trust(nil)
	require.Equal(t, "auth_failed", e.reason(omar))
	require.Equal(t, "auth_failed", e.reason(sara1))
}

// The content scan is spared for a trusted sender, and has its say again after.
func TestTrustTakenBackScansContent(t *testing.T) {
	e := trustEnv{t, newLabelService(t, "", "de")}
	id := e.mail("sara@acme.com", workspace, "warning", "ai_fraud")
	e.trust(map[string]string{"sara@acme.com": "acme-com.gappssmtp.com"})
	require.Equal(t, gomail.ReasonTrusted, e.reason(id))
	enableSecurity(t, e.s)
	e.s.securityJudge = func(context.Context) (ai.Judge, error) {
		return &fakeJudge{p: map[string]float64{"phishing_fraud": 0.99}}, nil
	}
	e.scan()
	require.Equal(t, gomail.ReasonTrusted, e.reason(id))
	e.trust(nil)
	require.Equal(t, "ai_fraud", e.reason(id))
}

// A model that does not answer leaves no old warning behind.
func TestOldWarningGoesWhileTheModelFails(t *testing.T) {
	e := trustEnv{t, newLabelService(t, "", "de")}
	id := e.mail("sara@acme.com", workspace, "warning", "auth_failed")
	enableSecurity(t, e.s)
	e.s.securityJudge = func(context.Context) (ai.Judge, error) { return nil, errors.New("no model") }
	_, err := e.s.scanSecurityBatch(t.Context())
	require.Error(t, err)
	msg, err := e.s.GetMessage(t.Context(), id, false)
	require.NoError(t, err)
	require.NotEqual(t, gomail.SecurityFraud, msg.Security.Status)
}

func TestTrustsMore(t *testing.T) {
	with := func(m map[string]string) Settings { return Settings{TrustedSenders: m} }
	a := map[string]string{"a@x.example": "x.example"}
	require.True(t, trustsMore(with(a), with(nil)))
	require.False(t, trustsMore(with(a), with(a)))
	require.False(t, trustsMore(with(nil), with(a)))
	require.True(t, trustsMore(with(map[string]string{"a@x.example": "y.example"}), with(a)))
}

// Folding quoted text is the default, and turned on once for settings from before.
func TestCollapseQuotesByDefault(t *testing.T) {
	require.True(t, defaultSettings().CollapseQuotes)
	s := newLabelService(t, "", "de")
	for stored, want := range map[string]bool{
		`{"CollapseQuotes":false,"SettingsVersion":8}`: true,
		`{"CollapseQuotes":false,"SettingsVersion":9}`: false,
	} {
		_, err := s.db.Execute(t.Context(), "INSERT INTO settings(key, value) VALUES ('app', ?) ON CONFLICT(key) DO UPDATE SET value = excluded.value", stored)
		require.NoError(t, err)
		st, err := s.loadSettings(t.Context())
		require.NoError(t, err)
		require.Equal(t, want, st.CollapseQuotes, stored)
	}
}
