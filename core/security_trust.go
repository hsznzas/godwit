package core

import (
	"context"
	"encoding/json"
	"slices"
	"strings"

	"github.com/egoist/mygo/plugins/sqlite"
	gomail "github.com/godwit-email/godwit/core/mail"
	"github.com/godwit-email/godwit/core/store"
)

// MaxTrustedSenders bounds Settings.TrustedSenders.
const MaxTrustedSenders = 5000

// nativeVerdicts is the version of the rules in gomail.EvaluateSecurity that
// stored warnings were given by: raising it looks at them once more. 1 knows
// Google's signature for a Workspace domain with no key of its own.
const nativeVerdicts = 1

// trustsMore reports whether st trusts a sender that stored does not, or on
// other evidence.
func trustsMore(st, stored Settings) bool {
	for key, on := range st.TrustedSenders {
		if had, ok := stored.TrustedSenders[key]; !ok || had != on {
			return true
		}
	}
	return false
}

// requeueVerdicts queues a fresh scan of the mail whose warning, or whose
// lack of one for a trusted sender, the rules or the user's trust no longer
// give. It runs once per version of the rules and set of trusted senders
// (meta security_verdicts). The user's own verdicts stay, and so do the
// content scan's, unless the sender is trusted now.
func (s *Service) requeueVerdicts(ctx context.Context, trusted map[string]string) error {
	b, err := json.Marshal(struct {
		Rules   int
		Trusted map[string]string
	}{nativeVerdicts, trusted})
	if err != nil {
		return err
	}
	rows, err := s.db.Query(ctx, "SELECT value FROM meta WHERE key = 'security_verdicts'")
	if err != nil {
		return err
	}
	if len(rows.Values) > 0 && store.Str(rows.Values[0][0]) == string(b) {
		return nil
	}
	const cond = `security_scanned_at > 0 AND (security_status IN ('warning', 'needs_review') OR security_reason = '` + gomail.ReasonTrusted + `')
		AND COALESCE(security_reason, '') NOT IN ` + gomail.ManualSecuritySQL
	var found []any
	err = store.Chunks(ctx, s.db, 0, securityQueueChunk, func(after int64, limit int) (string, []any) {
		return "SELECT id, from_addr, auth_results, security_status, security_reason FROM messages WHERE id > ? AND " + cond + " ORDER BY id LIMIT ?", []any{after, limit}
	}, func(rows sqlite.Rows) (int64, error) {
		for _, r := range rows.Values {
			if verdictStale(trusted, store.Str(r[1]), store.Str(r[2]), store.Str(r[3]), store.Str(r[4])) {
				found = append(found, r[0])
			}
		}
		return store.Int(rows.Values[len(rows.Values)-1][0]), nil
	})
	if err != nil {
		return err
	}
	for batch := range slices.Chunk(found, 100) {
		// The same condition again: a verdict given since the read stays. The
		// old one goes at once, as the scan writes none while the model fails.
		if _, err := s.db.Execute(ctx, "UPDATE messages SET security_scanned_at = 0, security_status = NULL, security_reason = NULL WHERE id IN ("+placeholders(len(batch))+") AND "+cond, batch...); err != nil {
			return err
		}
	}
	// Written after the last batch: a failure half way runs it all again.
	_, err = s.db.Execute(ctx, "INSERT OR REPLACE INTO meta(key, value) VALUES ('security_verdicts', ?)", string(b))
	return err
}

// verdictStale reports whether a stored verdict is no longer what a scan gives.
func verdictStale(trusted map[string]string, from, authResults, status, reason string) bool {
	rep := gomail.EvaluateSecurity(from, authResults)
	covered := len(gomail.TrustedBy(trusted, rep)) > 0
	if reason == gomail.ReasonTrusted {
		return !covered
	}
	if covered || strings.HasPrefix(reason, "ai_") {
		return covered
	}
	st, why := gomail.SecurityReportToDB(rep)
	return st != status || why != reason
}
