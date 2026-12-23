package repository

import (
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/notification"
)

// В карточке passengerId и guestIds уже указывают на места внутри заказа.
// Сохраняем эти связи без имен и ссылок на профили из согласий.
func maskStaffOrder(view map[string]any) {
	group := view["passengers"].([]checkout.Passenger)
	masked := make([]checkout.Passenger, len(group))
	for i, p := range group {
		masked[i] = checkout.Passenger{
			PassengerID: p.PassengerID, Category: p.Category, DisplayName: fmt.Sprintf("Пассажир №%d", i+1),
		}
	}
	view["passengers"] = masked
	view["consents"] = []checkout.ConsentRecord{}
	view["documents"] = []checkout.Document{}
	for _, item := range view["services"].([]map[string]any) {
		details := item["details"].(map[string]any)
		delete(details, "ticketNumber")
		delete(details, "bookingNumber")
	}
	switch payment := view["payment"].(type) {
	case Payment:
		payment.URL = ""
		view["payment"] = payment
	case map[string]any:
		delete(payment, "checkoutUrl")
	default:
		delete(view, "payment")
	}
	// Идентификатор уведомления о готовности содержит ID оригинала.
	if history, ok := view["notifications"].([]notification.Notification); ok {
		for i, event := range history {
			if strings.HasPrefix(event.EventID, "document-") {
				history[i].EventID = fmt.Sprintf("event-%x", sha256.Sum256([]byte(event.EventID)))
			}
		}
	}
}
