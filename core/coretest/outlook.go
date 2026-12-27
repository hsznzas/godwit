package coretest

import (
	"net/url"
	"slices"
	"strconv"
	"testing"

	"github.com/godwit-email/godwit/core"
	"github.com/godwit-email/godwit/core/auth"
	"github.com/godwit-email/godwit/core/internal/testmail"
	"github.com/godwit-email/godwit/core/internal/testoauth"
)

// AddOutlookIMAP adds email as an Outlook account receiving over a fake IMAP
// server, signed in with OAuth at a fake sign-in server whose grant allows
// Microsoft Graph, and makes a fake Graph server the provider's Graph slot,
// all until t ends, for core.Service.SwitchToGraph. It returns the sign-in
// server's token URL and the Graph server's API root.
func (e *Env) AddOutlookIMAP(t *testing.T, email string) (acc core.Account, tokenURL, graphURL string) {
	t.Helper()
	acc, oa, graphURL := e.addOutlookIMAP(t, email)
	return acc, oa.TokenURL, graphURL
}

func (e *Env) addOutlookIMAP(t *testing.T, email string) (acc core.Account, oa *testoauth.Server, graphURL string) {
	t.Helper()
	oa = testoauth.Start(t)
	oa.GrantScope("openid email offline_access IMAP.AccessAsUser.All SMTP.Send Mail.ReadWrite Mail.Send")
	core.SetOAuthConfigForTest(t, func(provider string) (auth.OAuthConfig, error) {
		if provider == core.ProviderOutlookCalendar {
			return oa.Config("openid", "email"), nil
		}
		p, ok := auth.ByID(provider)
		if !ok || p.OAuth == nil {
			return auth.OAuthConfig{}, auth.ErrOAuthNotConfigured
		}
		cfg := oa.Config(append(slices.Clone(p.OAuth.Scopes), "offline_access")...)
		cfg.GraphSend, cfg.GraphRead = p.OAuth.GraphSend, p.OAuth.GraphRead
		return cfg, nil
	})
	g := testmail.StartGraph(t)
	g.SetTokenValidator(oa.ValidAccess)
	u, err := url.Parse(g.URL())
	if err != nil {
		t.Fatal(err)
	}
	port, _ := strconv.Atoi(u.Port())
	core.SetGraphSlotForTest(t, core.Server{Protocol: auth.Graph, Host: u.Hostname(), Port: port, Security: core.SecurityNone, Path: u.Path})

	im := testmail.StartIMAP(t, testmail.WithXOAuth2Func(oa.ValidAccess))
	addr, _ := testmail.StartSMTP(t, testmail.WithXOAuth2Func(oa.ValidAccess))
	ih, ip := splitHostPort(t, im.Addr)
	sh, sp := splitHostPort(t, addr)
	flow, authURL, err := e.Svc.BeginOAuth(t.Context(), "outlook", email, core.OAuthClient{})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := e.Svc.AwaitOAuth(t.Context(), flow)
		done <- err
	}()
	oa.Browse(t, authURL, email)
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	acc, err = e.Svc.AddAccount(t.Context(), core.AccountInput{Email: email, Provider: "outlook", OAuthFlowID: flow,
		Receiving: core.Server{Protocol: auth.IMAP, Host: ih, Port: ip, Security: core.SecurityNone},
		Sending:   core.Server{Protocol: auth.SMTP, Host: sh, Port: sp, Security: core.SecurityNone}})
	if err != nil {
		t.Fatal(err)
	}
	return acc, oa, g.URL()
}

// Calendars is a fake of Outlook's calendars.
type (
	Calendars     = testmail.Calendars
	CalendarEvent = testmail.CalendarEvent
)

// AddOutlookCalendars adds email as an Outlook account (AddOutlookIMAP) and
// serves its calendars until t ends. browse is what its user does with a
// sign-in page: signs in as email.
func (e *Env) AddOutlookCalendars(t *testing.T, email string) (acc core.Account, cals *Calendars, browse func(authURL string)) {
	t.Helper()
	acc, oa, _ := e.addOutlookIMAP(t, email)
	cals = testmail.StartCalendars(t, oa.ValidAccess)
	core.SetCalendarURLForTest(t, core.ProviderOutlookCalendar, cals.URL())
	return acc, cals, func(authURL string) { oa.Browse(t, authURL, email) }
}
