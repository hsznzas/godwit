package core

import (
	"context"
	"errors"
	"regexp"
	"slices"
	"strings"
	"unicode"

	gomail "github.com/godwit-email/godwit/core/mail"
)

// Payment mail is never deleted by AI, by programs or by a cleanup list, only
// archived, and the mail list never makes it a quiet row. It is told by its
// words, not by the Bills label alone: a label waits for a model to answer,
// and mail synced before the labels has none. It errs toward calling mail a
// payment: a promotion kept costs less than a receipt lost.
var (
	paymentWords = regexp.MustCompile(`(?i)\b(?:` + strings.Join([]string{
		`e-?invoices?`, `invoices?`, `invoiced`, `receipts?`, `payments?`, `payouts?`, `prepaid`, `unpaid`, `pay (?:now|your|by|the)`,
		`(?:was|is|been|you|we|have|has|already|fully|not) paid`, `paid (?:in full|on|by|with|for)`, `paid:`,
		`billing`, `billed`, `(?:your|new|monthly|utility|phone|electricity|water) (?:\S+ ){0,3}bills?`, `bill (?:is|for|due|from)`,
		`refund(?:s|ed)?`, `reimburse(?:d|ment|ments)?`, `(?:was|been|be|were|you) charged`, `charges`, `chargeback`, `(?:new|your|this|card|recent) charge`,
		`overdue`, `past due`, `amount due`, `balance due`,
		`direct debit`, `(?:credit|debit|payment|bank) cards?`, `card (?:was |has been |is )?(?:declined|expir\w+|ending)`, `mada`, `pos`,
		`(?:your|this) (?:recent |last )?purchase`, `purchase (?:confirm\w+|receipt|from|of|at)`, `transactions?`,
		`(?:bank|wire|money|funds?|incoming|outgoing) transfers?`, `transfer(?:red)? (?:of|to your)`, `remittance`, `deposit(?:s|ed)?`, `withdrawals?`,
		`salary`, `payroll`, `payslips?`, `(?:your|account|bank|card|monthly|e-?) ?(?:\S+ ){0,3}statements?`, `statement is (?:ready|available)`,
		`renews?`, `renewals?`, `renewing`, `(?:was|been|is|has|auto-?) ?renewed`, `auto-?renew\w*`,
		`order (?:confirmation|confirmed|receipt|total)`, `instal?lments?`, `vat`, `zakat`, `iban`,
		`facturas?`, `factures?`, `paiements?`, `prélèvements?`, `virements?`, `votre reçu`, `pagos?`, `cobros?`, `transferencias?`, `pagamentos?`, `pagament[oi]`,
		`fatture?`, `fatturas?`, `faturas?`, `recibos?`, `betaling(?:en)?`, `facturen`, `faktur[ay]`,
	}, "|") + `)(?:[^\pL\pN]|$)`)

	// paymentRoots are matched anywhere: languages that build words together,
	// have no spaces or start with letters \b does not know.
	paymentRoots = []string{
		"rechnung", "zahlung", "mahnung", "abbuchung", "lastschrift",
		"发票", "發票", "账单", "帳單", "付款", "支付", "收据", "收據", "退款", "扣款", "请款", "請求書", "領収書", "支払", "決済", "引き落とし", "결제", "영수증", "청구서", "환불",
		"счет на", "счёт", "оплат", "платеж", "платёж", "квитанц", "hóa đơn", "thanh toán", "płatno", "ödeme",
	}

	// arabicPayment starts at a word, after the letters Arabic writes onto it
	// ("and", "the", "by"), as foldArabic leaves them.
	arabicPayment = regexp.MustCompile(`(?:^|[^\p{L}])[وفبل]?(?:ال|ل)?(?:` + strings.Join([]string{
		"فاتور", "فواتير", "دفع", "تدفع", "مدفوع", "سداد", "ايصال", "حوالة", "حوالات", "حوالتك", "تحويل", "خصم من", "تم خصم", "مبلغ", "رصيد",
		"استرداد", "استرجاع", "مشتريات", "شراء", "شرائي", "راتب", "كشف حساب", "قسط", "اقساط", "تجديد", "بطاقتك", "ضريب", "رسوم",
		"سحب من", "ايداع", "اشتراكك (?:سينتهي|ينتهي|سيتجدد|يتجدد|انتهى)",
	}, "|") + `)`)

	// An amount with its currency: a sign needs cents or thousands ("$12.00",
	// "$1,200", not "$10 off"), or words that it moved.
	paymentAmount = regexp.MustCompile(`(?i)[$€£¥₹]\s?\d[\d,]*\.\d{2}\b|[$€£¥₹]\s?\d{1,3}(?:,\d{3})+|\d[\d.]*,\d{2}\s?€|` +
		`\b(?:total|sent|received|paid)\b[^.\n]{0,20}[$€£¥₹]\s?\d|` +
		`\b(?:usd|eur|gbp|sar|sr|aed|kwd|qar|bhd|omr|egp)\s?\d|\d\s?(?:usd|eur|gbp|sar|sr|aed|kwd|qar|bhd|omr|egp)\b|` +
		`[\d٠-٩]\s?(?:ريال|ر\.\s?س|د\.\s?ا|درهم|دينار|جنيه)|(?:ريال|درهم|دينار|جنيه)\s?[\d٠-٩]|﷼`)

	paymentSenders = []string{"billing", "bills", "invoice", "invoices", "invoicing", "receipt", "receipts", "payment", "payments", "pay", "payroll", "statement", "statements", "refunds"}
)

// foldArabic lowers s, drops Arabic diacritics and the tatweel, and writes
// every form of alef alike.
func foldArabic(s string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == 'ـ' || r >= 'ً' && r <= 'ْ':
			return -1
		case r == 'أ' || r == 'إ' || r == 'آ' || r == 'ٱ':
			return 'ا'
		}
		return unicode.ToLower(r)
	}, s)
}

// IsPaymentMail reports whether mail of a sender, subject and start of text
// is about money paid, owed or moved.
func IsPaymentMail(from, subject, snippet string) bool {
	if slices.ContainsFunc(addrWords(from), func(w string) bool { return slices.Contains(paymentSenders, w) }) {
		return true
	}
	name := from
	if a, err := gomail.ParseAddress(from); err == nil {
		name = a.Name
	}
	text := foldArabic(name + "\n" + subject + "\n" + snippet)
	if paymentWords.MatchString(text) || arabicPayment.MatchString(text) || paymentAmount.MatchString(text) {
		return true
	}
	return slices.ContainsFunc(paymentRoots, func(r string) bool { return strings.Contains(text, r) })
}

// ErrPaymentKept: a program or a plugin asked to delete mail about a payment.
var ErrPaymentKept = errors.New("mail about a payment is never deleted or moved to Trash or Junk; it can be archived")

// keepPayments refuses, for a caller that is not the user, ids with any mail
// about a payment.
func (s *Service) keepPayments(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}
	cs, err := s.pickMail(ctx, ids, nil)
	if err != nil {
		return err
	}
	if slices.ContainsFunc(cs, candidate.payment) {
		return ErrPaymentKept
	}
	return nil
}

// keepPaymentsFrom is keepPayments for a move to folder: only Trash and Junk
// lose mail.
func (s *Service) keepPaymentsFrom(ctx context.Context, ids []int64, folder int64) error {
	r, err := s.db.Query(ctx, "SELECT 1 FROM folders WHERE id = ? AND role IN ('trash', 'junk')", folder)
	if err != nil || len(r.Values) == 0 {
		return err
	}
	return s.keepPayments(ctx, ids)
}

func targetIDs(ts []target) []int64 {
	ids := make([]int64, len(ts))
	for i, t := range ts {
		ids[i] = t.id
	}
	return ids
}

// IsAutomatedSender reports whether an address is a machine's, as a no-reply's
// or a newsletter's.
func IsAutomatedSender(from string) bool { return automatedSender(from) }
