package jmap_test

import (
	"context"
	"errors"
	"testing"

	gojmap "git.sr.ht/~rockorager/go-jmap"

	"github.com/godwit-email/godwit/backend"
	"github.com/godwit-email/godwit/backend/jmap"
)

// An email keeps its id as it goes from Drafts to Sent: purging the draft
// must not destroy the mail sent.
func TestPurgeLeavesAnEmailThatLeftItsMailbox(t *testing.T) {
	srv := newTestServer(t, "alice@example.com")
	r := jmap.New(jmap.Config{
		SessionURL: srv.URL() + "/.well-known/jmap",
		Credentials: func(context.Context) (backend.Credentials, error) {
			return backend.Credentials{Username: "alice@example.com", Password: "secret"}, nil
		},
	})
	defer r.Close()
	ctx := context.Background()
	res, err := r.Apply(ctx, backend.Append{To: backend.FolderRef(srv.drafts), Raw: []byte(testRaw)})
	if err != nil || res.Outcome != backend.Done {
		t.Fatalf("append: %+v, %v", res, err)
	}
	at := backend.Location{Folder: backend.FolderRef(srv.drafts), Ref: res.Ref}
	if res, err = r.Apply(ctx, backend.Move{At: at, To: backend.FolderRef(srv.sent)}); err != nil || res.Outcome != backend.Done {
		t.Fatalf("move: %+v, %v", res, err)
	}
	count := func(m gojmap.ID) int { return len(mailboxEmails(t, srv.Server, m)) }
	if _, err := r.Apply(ctx, backend.Purge{At: at}); !errors.Is(err, backend.ErrNotFound) {
		t.Fatalf("purge of a draft that was sent: %v, want ErrNotFound", err)
	}
	if n := count(srv.sent); n != 1 {
		t.Fatalf("%d mails in Sent after the purge, want 1", n)
	}
	at.Folder = backend.FolderRef(srv.sent)
	if res, err := r.Apply(ctx, backend.Purge{At: at}); err != nil || res.Outcome != backend.Done || count(srv.sent) != 0 {
		t.Fatalf("purge where it is: %+v, %v", res, err)
	}
}
