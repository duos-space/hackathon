package notification

import "testing"

func TestPassengerActions(t *testing.T) {
	for _, kind := range []string{"support", "reply_required", "flight_cancelled", "ticket_problem"} {
		if templates[kind].action != "Проверить статус в заказе" {
			t.Errorf("ожидалось доступное пассажиру действие для %s", kind)
		}
	}
}
