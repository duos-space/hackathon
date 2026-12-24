package repository

import (
	"errors"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/model"
)

func TestPaymentCaseResolution(t *testing.T) {
	for _, tc := range []struct {
		reason                string
		paymentOp             bool
		payment, refund, hold string
		want                  bool
	}{
		{"payment_unconfirmed", true, "confirmed", "", "", true},
		{"payment_unconfirmed", true, "pending", "", "released", false},
		{"payment_unconfirmed", true, "failed", "", "", true},
		{"payment_unconfirmed", true, "refund_pending", "", "", true},
		{"unknown_operation", true, "checking", "", "", false},
		{"unknown_operation", true, "refunded", "", "", true},
		{"unknown_operation", false, "confirmed", "pending", "", false},
		{"unknown_operation", false, "refund_pending", "confirmed", "", true},
		{"refund_unconfirmed", false, "refunded", "", "released", false},
		{"refund_unconfirmed", false, "refund_pending", "failed", "", false},
		{"refund_unconfirmed", false, "partially_refunded", "confirmed", "", true},
		{"release_unknown", true, "failed", "", "releasing", false},
		{"release_unknown", true, "refunded", "", "", false},
		{"release_unknown", true, "failed", "", "released", true},
		{"other", true, "confirmed", "confirmed", "released", false},
	} {
		if got := paymentResolved(tc.reason, tc.paymentOp, tc.payment, tc.refund, tc.hold); got != tc.want {
			t.Errorf("%+v, resolved=%t", tc, got)
		}
	}
}

func TestPaymentCaseActions(t *testing.T) {
	item := PaymentCase{Status: "open"}
	deny := func(action string) {
		t.Helper()
		before := item
		if !errors.Is(item.apply(action), model.ErrActionUnavailable) || item != before {
			t.Fatalf("команда %s изменила обращение %+v", action, before)
		}
	}
	deny("close")
	if err := item.apply("claim"); err != nil || item.Status != "in_progress" || !item.Mine {
		t.Fatalf("не взято в работу: %+v, %v", item, err)
	}
	deny("claim")
	deny("close")
	item.Resolved = true
	item.Mine = false
	deny("claim")
	deny("close")
	item.Mine = true
	if err := item.apply("close"); err != nil || item.Status != "closed" {
		t.Fatalf("не закрыто: %+v, %v", item, err)
	}
	deny("claim")
	deny("close")
}
