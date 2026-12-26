package core

import (
	"context"
	"slices"
)

// unifiedHidden are the accounts out of All Inboxes (Settings.UnifiedInboxHidden),
// as arguments of a query.
func (s *Service) unifiedHidden(ctx context.Context) ([]any, error) {
	st, err := s.loadSettings(ctx)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for id, hidden := range st.UnifiedInboxHidden {
		if hidden {
			ids = append(ids, id)
		}
	}
	slices.Sort(ids)
	out := make([]any, len(ids))
	for i, id := range ids {
		out[i] = id
	}
	return out, nil
}
