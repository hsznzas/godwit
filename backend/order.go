package backend

import (
	"cmp"
	"slices"
)

// syncFirst are the folders a round takes before the others, as a first sync
// can take long and these are what the user looks at.
var syncFirst = []Role{RoleInbox, RoleSent, RoleDrafts}

// SyncOrder is refs in the order a round takes them: the inbox, sent mail and
// drafts, then the others as they were. A folder's cursor is its own, so a
// round cut off resumes in any order.
func SyncOrder(refs []FolderRef, roles map[FolderRef]Role) []FolderRef {
	rank := func(ref FolderRef) int {
		if i := slices.Index(syncFirst, roles[ref]); i >= 0 {
			return i
		}
		return len(syncFirst)
	}
	return slices.SortedStableFunc(slices.Values(refs), func(a, b FolderRef) int { return cmp.Compare(rank(a), rank(b)) })
}
