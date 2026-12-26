package core

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIsPaymentMail(t *testing.T) {
	for _, c := range []struct {
		from, subject, snippet string
		want                   bool
	}{
		{"Host Billing Team <noreply@host.example>", "Action required", "", true},
		{"noreply@host.example", "Payment Failure And Pending Shutdown", "", true},
		{"shop@x.example", "Your receipt from Shop", "", true},
		{"billing@x.example", "Hello", "", true},
		{"invoice+statements@x.example", "Hello", "", true},
		{"news@x.example", "Thanks", "You were charged today", true},
		{"news@x.example", "Thanks", "Total: $18.00", true},
		{"bank@x.example", "Alert", "SAR 250 at a shop", true},
		{"a@x.example", "تم إصدار فاتورتك", "", true},
		{"a@x.example", "إيصال", "", true},
		{"a@x.example", "تمّ الدّفع بنجاح", "", true},
		{"a@x.example", "حوالة واردة", "", true},
		{"a@x.example", "您的发票", "", true},
		{"a@x.example", "Ihre Rechnung", "", true},
		{"a@x.example", "Płatność zakończona", "", true},
		{"a@x.example", "موعدنا حوالي الخامسة", "", false},

		{"a@x.example", "Your Netflix bill", "", true},
		{"a@x.example", "Your plan will auto renew", "", true},
		{"a@x.example", "Time to renew your domain", "", true},
		{"a@x.example", "Your subscription will renew soon", "", true},
		{"a@x.example", "Your statement", "", true},
		{"a@x.example", "Total: $1,200", "", true},
		{"a@x.example", "45 SR", "", true},
		{"a@x.example", "Mada POS 30.00", "", true},
		{"a@x.example", "You sent $50 to Ali", "", true},
		{"a@x.example", "Zahlungserinnerung", "", true},
		{"a@x.example", "Ihre Stromrechnung", "", true},
		{"a@x.example", "Mahnung", "", true},
		{"a@x.example", "Ihre Abbuchung", "", true},
		{"a@x.example", "Votre reçu", "", true},
		{"a@x.example", "سُحب من حسابك", "", true},
		{"a@x.example", "إيداع في حسابك", "", true},
		{"a@x.example", "عملية شرائية", "", true},
		{"a@x.example", "رسوم الخدمة", "", true},
		{"a@x.example", "اشتراكك سينتهي", "", true},
		{"a@x.example", "100 د.إ", "", true},
		{"a@x.example", "والدفع عند الاستلام", "", true},
		{"a@x.example", "250 ريال", "", true},
		{"a@x.example", "Get 20% off your next purchase", "", false},
		{"a@x.example", "Free of charge", "", false},
		{"a@x.example", "Who is in charge?", "", false},
		{"a@x.example", "Get paid to take surveys", "", false},
		{"a@x.example", "Renewed interest in gardening", "", false},
		{"a@x.example", "ريال مدريد يفوز", "", false},
		{"a@x.example", "مراتب النوم", "", false},
		{"a@x.example", "مدفع رمضان", "", false},
		{"a@x.example", "إلغاء اشتراكك في النشرة", "", false},
		{"noreply@x.example", "New login to your account", "Your account was accessed from a new address", false},
		{"news@x.example", "12 layouts we loved", "Save $10 on a course", false},
		{"Bill Gates <bill.g@x.example>", "Lunch?", "", false},
		{"William <w@x.example>", "Lunch on Thursday", "The bill passed", false},
		{"a@x.example", "Arriving today, 2 to 4 pm", "Your parcel is out for delivery", false},
		{"a@x.example", "توصيل طلبك اليوم", "", false},
		{"a@x.example", "Repaint the elevator", "", false},
	} {
		assert.Equal(t, c.want, IsPaymentMail(c.from, c.subject, c.snippet), "%s | %s | %s", c.from, c.subject, c.snippet)
	}
}

// Payment mail is left out of every delete AI, a program or a cleanup list
// makes, whether its words or its label tell it, and can still be archived.
func TestPaymentMailIsNeverDeleted(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", eml("news@x", "news@shop.example", "alice@example.com", "Weekly", old, "hello"))
	e.put(t, "INBOX", eml("paid@x", "news@shop.example", "alice@example.com", "Your payment failed", old, "hello"))
	e.put(t, "INBOX", eml("label@x", "news@shop.example", "alice@example.com", "Hello", old, "hello"))
	e.sync(t)
	news, paid, labelled := e.idOf(t, "news@x"), e.idOf(t, "paid@x"), e.idOf(t, "label@x")
	_, err := e.s.db.Execute(bg, `INSERT INTO labels(slug, name, description, color, icon, builtin, position) SELECT 'bill', 'Bills', '', 'amber', 'bill', 1, 1
		WHERE NOT EXISTS (SELECT 1 FROM labels WHERE slug = 'bill')`)
	require.NoError(t, err)
	_, err = e.s.db.Execute(bg, "INSERT INTO message_labels(message_id, label_id, source, active) SELECT ?, id, 'auto', 1 FROM labels WHERE slug = 'bill'", labelled)
	require.NoError(t, err)

	keep, skipped, err := e.s.trashable(bg, []int64{news, paid, labelled})
	require.NoError(t, err)
	assert.Equal(t, []int64{news}, keep, "Wit moves none to Trash or Junk")
	assert.Equal(t, map[string]int{ProtectPayment: 2}, skipped)

	// Checked by hand on a cleanup list, it still stays.
	l, err := e.s.ProposeCleanup(asProgram(), ProposeRequest{IDs: []int64{news, paid, labelled}})
	require.NoError(t, err)
	r, err := e.s.ConfirmCleanup(bg, l.ID, []int64{news, paid, labelled})
	require.NoError(t, err)
	assert.Equal(t, 1, r.Messages)
	assert.Equal(t, map[string]int{ProtectPayment: 2}, r.Skipped)
	assert.Equal(t, 1, e.shown(t, "paid@x"))
	assert.Equal(t, 1, e.shown(t, "label@x"))

	r, err = e.s.DeleteMail(asProgram(), DeleteRequest{IDs: []int64{paid, labelled}})
	require.NoError(t, err)
	assert.Zero(t, r.Messages)
	assert.Equal(t, map[string]int{ProtectPayment: 2}, r.Skipped)

	require.NoError(t, e.s.MoveToRole(bg, []int64{paid}, "archive"), "archiving is allowed")
}

// A new payment mail is a payment before it is recent: a Wit move to Trash
// lets recent mail go.
func TestRecentPaymentMailIsNotTrashed(t *testing.T) {
	clock := useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", eml("new@x", "news@shop.example", "alice@example.com", "Invoice 12", clock.Now().Format("Mon, 02 Jan 2006 15:04:05 -0700"), "b"))
	e.sync(t)
	keep, skipped, err := e.s.trashable(bg, []int64{e.idOf(t, "new@x")})
	require.NoError(t, err)
	assert.Empty(t, keep)
	assert.Equal(t, map[string]int{ProtectPayment: 1}, skipped)
}

// A program of the user's cannot move payment mail to Trash or Junk either,
// where it would be purged in time; the user can, and the program can archive.
func TestProgramCannotBinPaymentMail(t *testing.T) {
	useTestClock(t)
	e := newSyncEnv(t)
	e.put(t, "INBOX", eml("news@x", "news@shop.example", "alice@example.com", "Weekly", old, "hello"))
	e.put(t, "INBOX", eml("paid@x", "news@shop.example", "alice@example.com", "Your invoice", old, "hello"))
	e.sync(t)
	news, paid := e.idOf(t, "news@x"), e.idOf(t, "paid@x")
	trash := int64(e.count(t, "SELECT id FROM folders WHERE role = 'trash'"))
	require.ErrorIs(t, e.s.Delete(asProgram(), []int64{news, paid}), ErrPaymentKept)
	require.ErrorIs(t, e.s.Move(asProgram(), []int64{paid}, trash), ErrPaymentKept)
	require.ErrorIs(t, e.s.keepPaymentsFrom(bg, []int64{paid}, trash), ErrPaymentKept, "a plugin's move")
	require.NoError(t, e.s.Delete(asProgram(), []int64{news}))
	require.NoError(t, e.s.MoveToRole(asProgram(), []int64{paid}, "archive"))
	require.NoError(t, e.s.Delete(bg, []int64{paid}), "the user's own delete")
}
