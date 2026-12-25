package core

import (
	"bytes"
	"cmp"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base32"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"mime"
	"net/mail"
	"strings"
	"time"
)

// The account sync's encrypted message: a mail whose text is an AES-256-GCM
// box around a vaultDoc. The mail server, and anyone who gets into the
// mailbox, sees only the box; the key comes from the recovery code, which is
// random, never chosen by the user, and never leaves the user's devices.

const (
	vaultHeader     = "X-Godwit-Account-Sync"
	vaultFormat     = "1"
	vaultDocVersion = 1
	syncCodeBytes   = 20 // 160 bits: guessing it offline is hopeless
	syncCodeGroup   = 4
	vaultLine       = 76
)

var (
	// ErrAccountSyncCode is a recovery code that does not open the synced accounts.
	ErrAccountSyncCode = errors.New("the recovery code does not open these synced accounts")
	errVaultMessage    = errors.New("not an account sync message")
	syncCodeEncoding   = base32.StdEncoding.WithPadding(base32.NoPadding)
)

// syncKey is what a recovery code gives: one key to encrypt, one to
// fingerprint secrets for the local state.
type syncKey struct{ seal, mark []byte }

func newSyncCode() string {
	b := make([]byte, syncCodeBytes)
	rand.Read(b) // never fails
	return formatSyncCode(syncCodeEncoding.EncodeToString(b))
}

func formatSyncCode(raw string) string {
	var groups []string
	for len(raw) > syncCodeGroup {
		groups, raw = append(groups, raw[:syncCodeGroup]), raw[syncCodeGroup:]
	}
	return strings.Join(append(groups, raw), "-")
}

// parseSyncCode reads a code as a person types it: any case, any spacing, and
// the digits base32 leaves out as the letters they look like.
func parseSyncCode(code string) (canonical string, key syncKey, err error) {
	clean := strings.NewReplacer("-", "", " ", "", "\t", "", "\n", "", "\r", "", "0", "O", "1", "I", "8", "B").Replace(strings.ToUpper(code))
	b, err := syncCodeEncoding.DecodeString(clean)
	if err != nil || len(b) != syncCodeBytes {
		return "", syncKey{}, ErrAccountSyncCode
	}
	derive := func(info string) []byte {
		k, err2 := hkdf.Key(sha256.New, b, nil, info, sha256.Size)
		err = errors.Join(err, err2)
		return k
	}
	key = syncKey{seal: derive("godwit account sync seal v1"), mark: derive("godwit account sync mark v1")}
	return formatSyncCode(clean), key, err
}

// fingerprint tells whether a secret changed without keeping the secret: it is
// keyed, so the database gives nothing to guess passwords against.
func (k syncKey) fingerprint(v any) string {
	b, _ := json.Marshal(v) // plain structs of strings: never fails
	h := hmac.New(sha256.New, k.mark)
	h.Write(b)
	return hex.EncodeToString(h.Sum(nil)[:16])
}

func (k syncKey) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(k.seal)
	if err != nil {
		return nil, err
	}
	return cipher.NewGCM(block)
}

func vaultContext(email string) []byte {
	return []byte("godwit-account-sync:" + vaultFormat + ":" + syncEmail(email))
}

func syncEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// vaultSecrets are an account's keychain entries.
type vaultSecrets struct {
	Main        string `json:"main"`
	Send        string `json:"send,omitempty"`
	OAuthClient string `json:"oauth_client,omitempty"`
}

// vaultEntry is one synced account.
type vaultEntry struct {
	Config  ExportedAccount `json:"config"`
	Secrets vaultSecrets    `json:"secrets"`
	// At is when a device last wrote Config, SecretsAt Secrets (Unix
	// milliseconds, always later than what they replace): the newer wins.
	// Secrets are only ever stored with the servers they work on.
	At        int64 `json:"at"`
	SecretsAt int64 `json:"secrets_at"`
	// Refused is set once the server refused a device Secrets: a device whose
	// own work replaces them.
	Refused bool `json:"refused,omitempty"`
}

// vaultDoc is the synced accounts by address. Removed are the addresses a
// device removed and when, so another device's older entry does not bring
// them back.
type vaultDoc struct {
	Version  int                   `json:"version"`
	Accounts map[string]vaultEntry `json:"accounts"`
	Removed  map[string]int64      `json:"removed,omitempty"`
}

// mergeVaults is the newest entry or removal of each address over docs. Two
// devices that wrote at once each left a doc; neither one's change is lost.
func mergeVaults(docs []vaultDoc) vaultDoc {
	out := vaultDoc{Version: vaultDocVersion, Accounts: map[string]vaultEntry{}, Removed: map[string]int64{}}
	for _, d := range docs {
		for email, e := range d.Accounts {
			if have, ok := out.Accounts[email]; ok {
				e = mergeEntries(have, e)
			}
			out.Accounts[email] = e
		}
		for email, at := range d.Removed {
			out.Removed[email] = max(out.Removed[email], at)
		}
	}
	for email, at := range out.Removed {
		if e, ok := out.Accounts[email]; !ok {
			continue
		} else if e.changedAt() > at {
			delete(out.Removed, email)
		} else {
			delete(out.Accounts, email)
		}
	}
	return out
}

func (e vaultEntry) changedAt() int64 { return max(e.At, e.SecretsAt) }

// mergeEntries keeps the newer settings and the newer secrets of two entries.
// When they name different servers it keeps one entry whole: a password must
// not end up with a server it was not given for.
func mergeEntries(a, b vaultEntry) vaultEntry {
	if !sameServers(a.Config, b.Config) {
		if cmp.Or(cmp.Compare(b.changedAt(), a.changedAt()), cmp.Compare(b.SecretsAt, a.SecretsAt)) > 0 {
			return b
		}
		return a
	}
	out := a
	if b.At > a.At {
		out.Config, out.At = b.Config, b.At
	}
	switch {
	case b.Secrets == a.Secrets:
		out.SecretsAt, out.Refused = max(a.SecretsAt, b.SecretsAt), a.Refused || b.Refused
	case b.SecretsAt > a.SecretsAt:
		out.Secrets, out.SecretsAt, out.Refused = b.Secrets, b.SecretsAt, b.Refused
	}
	return out
}

// sealVault is doc as a mail for the mailbox of email.
func sealVault(key syncKey, email string, doc vaultDoc, now time.Time) ([]byte, error) {
	plain, err := json.Marshal(doc)
	if err != nil {
		return nil, err
	}
	aead, err := key.aead()
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, aead.NonceSize())
	rand.Read(nonce)
	text := base64.StdEncoding.EncodeToString(aead.Seal(nonce, nonce, plain, vaultContext(email)))

	addr := (&mail.Address{Name: "Godwit", Address: email}).String()
	var b bytes.Buffer
	for _, h := range [][2]string{
		{"From", addr}, {"To", addr},
		{"Subject", mime.QEncoding.Encode("utf-8", "Godwit account sync (encrypted, please keep)")},
		{"Date", now.Format(time.RFC1123Z)},
		{"Message-ID", "<" + strings.ToLower(rand.Text()) + "@account-sync.godwit.invalid>"}, // Gmail drops a second message with the same one
		{vaultHeader, vaultFormat},
		{"MIME-Version", "1.0"}, {"Content-Type", "text/plain; charset=us-ascii"},
	} {
		fmt.Fprintf(&b, "%s: %s\r\n", h[0], h[1])
	}
	b.WriteString("\r\n")
	for len(text) > vaultLine {
		b.WriteString(text[:vaultLine] + "\r\n")
		text = text[vaultLine:]
	}
	b.WriteString(text + "\r\n")
	return b.Bytes(), nil
}

// openVault reads a mail sealVault made: errVaultMessage when it is some other
// mail, ErrAccountSyncCode when key does not open it.
func openVault(key syncKey, email string, raw []byte) (vaultDoc, error) {
	m, err := mail.ReadMessage(bytes.NewReader(raw))
	if err != nil || m.Header.Get(vaultHeader) == "" {
		return vaultDoc{}, errVaultMessage
	}
	var body bytes.Buffer
	if _, err := body.ReadFrom(m.Body); err != nil {
		return vaultDoc{}, errVaultMessage
	}
	box, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(body.String()), ""))
	if err != nil {
		return vaultDoc{}, errVaultMessage
	}
	aead, err := key.aead()
	if err != nil {
		return vaultDoc{}, err
	}
	n := aead.NonceSize()
	if len(box) < n {
		return vaultDoc{}, errVaultMessage
	}
	plain, err := aead.Open(nil, box[:n], box[n:], vaultContext(email))
	if err != nil {
		return vaultDoc{}, ErrAccountSyncCode
	}
	var doc vaultDoc
	if err := json.Unmarshal(plain, &doc); err != nil {
		return vaultDoc{}, fmt.Errorf("read synced accounts: %w", err)
	}
	if doc.Version != vaultDocVersion {
		return vaultDoc{}, fmt.Errorf("%w: synced accounts version %d", ErrUnsupportedExportVersion, doc.Version)
	}
	return doc, nil
}
