package imapbackend

import (
	"context"
	"errors"
	"fmt"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	"github.com/godwit-email/godwit/backend"
)

const (
	// maxVaultMessage bounds one vault message: anyone who can put mail in the
	// mailbox can put it in the folder too.
	maxVaultMessage = 32 << 20
	// maxVaultMessages is how many of the newest messages ReadVault reads.
	maxVaultMessages = 20
)

// isVault reports whether d is the account sync's folder: at the top, or under
// INBOX on servers that keep every folder there.
func isVault(d *imap.ListData) bool {
	return d.Mailbox == backend.VaultFolder ||
		d.Delim != 0 && d.Mailbox == "INBOX"+string(d.Delim)+backend.VaultFolder
}

// vaultFolder is the vault folder's name on the server, "" when there is none.
func vaultFolder(c *imapclient.Client) (string, error) {
	list, err := c.List("", "*", nil).Collect()
	if err != nil {
		return "", err
	}
	for _, d := range list {
		if isVault(d) && Selectable(d) {
			return d.Mailbox, nil
		}
	}
	return "", nil
}

func createVaultFolder(c *imapclient.Client) (string, error) {
	err := c.Create(backend.VaultFolder, nil).Wait()
	if err == nil {
		return backend.VaultFolder, nil
	}
	var refused *imap.Error
	if !errors.As(err, &refused) {
		return "", err
	}
	// Servers whose personal namespace is INBOX refuse a folder beside it.
	list, lerr := c.List("", "INBOX", nil).Collect()
	if lerr != nil || len(list) == 0 || list[0].Delim == 0 {
		return "", errors.Join(err, lerr)
	}
	name := "INBOX" + string(list[0].Delim) + backend.VaultFolder
	if nerr := c.Create(name, nil).Wait(); nerr != nil {
		return "", errors.Join(err, nerr)
	}
	return name, nil
}

// ReadVault implements backend.VaultStore.
func (r *Receiver) ReadVault(ctx context.Context) (_ map[backend.Location][]byte, err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return nil, err
	}
	defer wd.stop(&err)
	if !c.Caps().Has(imap.CapUIDPlus) {
		return nil, backend.ErrVaultUnsupported
	}
	name, err := vaultFolder(c)
	if err != nil || name == "" {
		return nil, err
	}
	sel, err := c.Select(name, &imap.SelectOptions{ReadOnly: true}).Wait()
	if err != nil {
		return nil, err
	}
	if sel.NumMessages == 0 {
		return nil, nil
	}
	var all imap.SeqSet
	all.AddRange(1, sel.NumMessages)
	heads, err := c.Fetch(all, &imap.FetchOptions{UID: true, RFC822Size: true}).Collect()
	if err != nil {
		return nil, err
	}
	var uids []imap.UID
	for _, m := range heads {
		if m.RFC822Size <= maxVaultMessage {
			uids = append(uids, m.UID)
		}
	}
	uids = uids[max(0, len(uids)-maxVaultMessages):]
	if len(uids) == 0 {
		return nil, nil
	}
	sec := &imap.FetchItemBodySection{Peek: true}
	msgs, err := c.Fetch(imap.UIDSetNum(uids...), &imap.FetchOptions{UID: true, BodySection: []*imap.FetchItemBodySection{sec}}).Collect()
	if err != nil {
		return nil, err
	}
	out := make(map[backend.Location][]byte, len(msgs))
	for _, m := range msgs {
		at := backend.Location{Folder: backend.FolderRef(name), Ref: backend.MessageRef(Encode(sel.UIDValidity, uint32(m.UID)))}
		out[at] = m.FindBodySection(sec)
	}
	return out, nil
}

// WriteVault implements backend.VaultStore.
func (r *Receiver) WriteVault(ctx context.Context, raw []byte) (err error) {
	defer r.trace(&err)
	if len(raw) > maxVaultMessage {
		return fmt.Errorf("imapbackend: a vault message of %d bytes is too large", len(raw))
	}
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return err
	}
	defer wd.stop(&err)
	if !c.Caps().Has(imap.CapUIDPlus) {
		return backend.ErrVaultUnsupported
	}
	name, err := vaultFolder(c)
	if err == nil && name == "" {
		name, err = createVaultFolder(c)
	}
	if err != nil {
		return err
	}
	// \Seen: it is not mail to tell the user about.
	_, err = appendTo(c, wd, backend.Append{To: backend.FolderRef(name), Raw: raw, Flags: backend.Flags{Seen: true}})
	return err
}

// RemoveVault implements backend.VaultStore. Gmail keeps a message expunged
// from a label in All Mail, so there each one goes through the trash.
func (r *Receiver) RemoveVault(ctx context.Context, at []backend.Location) (err error) {
	defer r.trace(&err)
	c, wd, err := r.guarded(ctx)
	if err != nil {
		return err
	}
	defer wd.stop(&err)
	trash := ""
	if c.Caps().Has(GmailFeature) {
		if trash, err = trashFolder(c); err != nil {
			return err
		}
	}
	for _, loc := range at {
		if trash != "" {
			uid, err := selectAt(c, loc)
			if err != nil {
				return err
			}
			validity, dst, err := moveUID(c, imap.UIDSetNum(uid), trash)
			if err != nil {
				return err
			}
			if dst == 0 {
				continue // already gone, or in the trash, which Gmail empties itself
			}
			loc = backend.Location{Folder: backend.FolderRef(trash), Ref: backend.MessageRef(Encode(validity, dst))}
		}
		if _, err := purge(c, backend.Purge{At: loc}); err != nil {
			return err
		}
	}
	return nil
}

func trashFolder(c *imapclient.Client) (string, error) {
	list, err := c.List("", "*", nil).Collect()
	if err != nil {
		return "", err
	}
	for i, role := range Roles(list) {
		if role == backend.RoleTrash && Selectable(list[i]) {
			return list[i].Mailbox, nil
		}
	}
	return "", fmt.Errorf("imapbackend: the server lists no trash folder")
}
