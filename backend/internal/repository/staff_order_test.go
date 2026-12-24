package repository

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/notification"
)

func TestMaskStaffOrder(t *testing.T) {
	passengers := []checkout.Passenger{
		{PassengerID: "slot-2", DisplayName: "private-name", Category: "child"},
		{PassengerID: "slot-1", DisplayName: "private-adult", Category: "adult"},
	}
	ticket := map[string]any{"ticketNumber": "private-ticket", "passengerId": "slot-2"}
	hotel := map[string]any{"bookingNumber": "private-booking", "guestIds": []string{"slot-1", "slot-2"}}
	payment := map[string]any{"checkoutUrl": "https://private-checkout", "status": "pending"}
	messages := []notification.Notification{{EventID: "document-private-id", Kind: "document"}, {EventID: "boarding-1", Kind: "boarding"}}
	view := map[string]any{
		"passengers":    passengers,
		"consents":      []checkout.ConsentRecord{{PassengerID: "slot-1", TravellerID: "private-traveller"}},
		"services":      []map[string]any{{"details": ticket, "caseId": "case-1"}, {"details": hotel}},
		"documents":     []checkout.Document{{ID: "private-id"}},
		"payment":       payment,
		"notifications": messages,
	}
	maskStaffOrder(view)
	data, err := json.Marshal(view)
	if err != nil || strings.Contains(string(data), "private") {
		t.Fatal("Защищенные данные попали в ответ")
	}
	for _, field := range []string{"consents", "documents"} {
		if !strings.Contains(string(data), `"`+field+`":[]`) {
			t.Fatalf("Нужен пустой массив %s", field)
		}
	}
	masked := view["passengers"].([]checkout.Passenger)
	if len(masked) != 2 || masked[0].PassengerID != ticket["passengerId"] || masked[0].DisplayName != "Пассажир №1" ||
		masked[0].Category != "child" || masked[1].DisplayName != "Пассажир №2" || passengers[0].DisplayName != "private-name" {
		t.Fatal("Обезличивание нарушило привязку к месту или изменило снимок")
	}
	if messages[0].EventID == "" || messages[1].EventID != "boarding-1" {
		t.Fatal("Нарушены идентификаторы уведомлений")
	}
	if view["payment"].(map[string]any)["status"] != "pending" || view["services"].([]map[string]any)[0]["caseId"] != "case-1" {
		t.Fatal("Потеряны статус оплаты или обращение")
	}
	view["payment"] = Payment{Status: "pending", URL: "https://private-checkout"}
	maskStaffOrder(view)
	if payment, ok := view["payment"].(Payment); !ok || payment.Status != "pending" || payment.URL != "" {
		t.Fatal("статус операции должен сохраниться без ссылки на оплату")
	}
}

func TestMaskStaffOrderPayment(t *testing.T) {
	payment := Payment{ID: "pay", Version: 2, Amount: 120000, Currency: "RUB", Status: "pending", URL: "https://payments.example.invalid/demo"}
	view := map[string]any{
		"passengers": []checkout.Passenger{},
		"services":   []map[string]any{},
		"payment":    payment,
	}
	maskStaffOrder(view)
	payment.URL = ""
	if view["payment"] != payment {
		t.Fatal("маскирование должно убрать только ссылку на оплату")
	}
}
