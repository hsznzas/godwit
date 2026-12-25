package backend_test

import (
	"testing"

	"github.com/godwit-email/godwit/backend"
	"github.com/stretchr/testify/assert"
)

func TestSyncOrder(t *testing.T) {
	refs := []backend.FolderRef{"banks", "archive", "drafts", "sent", "inbox", "blocked"}
	roles := map[backend.FolderRef]backend.Role{"archive": backend.RoleArchive, "drafts": backend.RoleDrafts, "sent": backend.RoleSent, "inbox": backend.RoleInbox}
	assert.Equal(t, []backend.FolderRef{"inbox", "sent", "drafts", "banks", "archive", "blocked"}, backend.SyncOrder(refs, roles))
	assert.Equal(t, backend.FolderRef("banks"), refs[0], "refs is left as it was")
	assert.Equal(t, refs, backend.SyncOrder(refs, nil))
}
