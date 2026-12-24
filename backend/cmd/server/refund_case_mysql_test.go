package main

import (
	"slices"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/repository"
)

func checkRefundCase(t *testing.T, b repository.Billing, provider *testProvider, id string, request func(string, string, string, string, int, any), advance func(), cancel func(string, int, ...string) cancellationOrder, run func(), reassign bool) {
	t.Helper()
	exec := func(query string, args ...any) {
		t.Helper()
		if _, err := b.DB.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	var actor string
	if err := b.DB.QueryRowContext(t.Context(), "SELECT account_id FROM account_trips WHERE order_id=?", id).Scan(&actor); err != nil {
		t.Fatal(err)
	}
	defer exec("DELETE FROM manager_operations WHERE actor_id=?", actor)
	order := cancel("hotel", 200, "hotel")
	run()
	provider.status = "canceled"
	advance()
	failed := provider.calls[len(provider.calls)-1]
	calls := len(provider.calls)
	if failed.ProviderID != "" || failed.PaymentID == "" {
		t.Fatal("нет запроса возврата")
	}
	if current := cancel("hotel", 200, "hotel"); len(current.Refunds) != 1 || current.Refunds[0].Status != "failed" || current.RefundedKopecks != 0 {
		t.Fatal("отказ провайдера принят за подтверждение")
	}

	list := func(cursor string) []repository.IssueCase {
		t.Helper()
		path := "/staff/cases"
		if cursor != "" {
			path += "?cursor=" + cursor
		}
		var page repository.Cases
		request("GET", path, "", "", 200, &page)
		return page.Items
	}
	exec("UPDATE accounts SET role='manager',permissions=JSON_ARRAY('view','edit') WHERE id=?", actor)
	items := list("")
	if len(items) != 1 || items[0].Order != id || items[0].Status != "open" || items[0].Refund == nil {
		t.Fatal("нет финансового обращения")
	}
	item := items[0]
	if item.ID == "" || item.ID == failed.Key || item.Refund.ID != failed.Key || item.Refund.Status != "failed" ||
		item.Refund.PaymentID != order.Payment.ID || item.Refund.Amount != failed.Amount || !slices.Equal(item.Refund.ServiceIDs, []string{"hotel"}) {
		t.Fatal("данные обращения не соответствуют возврату")
	}
	// Активная проверка посадки и финансовое обращение делят одну страницу.
	exec(`INSERT INTO boarding_cases(case_id,order_id,service_id,deadline,opened_at)
 VALUES(?,?,'ticket-slot-1',UTC_TIMESTAMP(6)+INTERVAL 1 HOUR,UTC_TIMESTAMP(6))`, id, id)
	mixed := list("")
	if len(mixed) != 2 || mixed[0].ID >= mixed[1].ID {
		t.Fatal("очередь не объединена")
	}
	next := list(mixed[0].ID)
	if len(next) != 1 || next[0].ID != mixed[1].ID {
		t.Fatal("пропуск обращения при смене страницы")
	}
	for _, row := range mixed {
		if row.ID == id && (row.Service != "ticket-slot-1" || row.Deadline == nil || row.Refund != nil || len(row.Attempts) != 0) {
			t.Fatal("неверная форма обращения по посадке")
		}
	}
	request("POST", "/staff/cases/"+id+"/actions", `{"action":"close"}`, "boarding", 409, nil)
	exec("UPDATE boarding_cases SET resolved_at=UTC_TIMESTAMP(6) WHERE case_id=?", id)
	path := "/staff/cases/" + item.ID + "/actions"
	const body = `{"action":"refund"}`
	request("POST", path, body, "retry", 403, nil)
	request("POST", path, `{"action":"close"}`, "early", 409, nil)
	// Повторный отказ освобождает обращение даже для сотрудника без edit.
	exec("UPDATE accounts SET permissions=JSON_ARRAY('view','refund') WHERE id=?", actor)
	request("POST", path, body, "declined", 200, nil)
	supervisor := paymentSupervisor(t, b.Accounts)
	if !reassign {
		// У исполнителя не было edit. Повторное сохранение прав не является отзывом.
		change := repository.ManagerChange{Action: "permissions", ID: actor, Grants: repository.Grants{Version: 1, Permissions: []string{"view", "refund"}}}
		if _, _, err := b.ChangeManager(t.Context(), supervisor, "same-rights", change); err != nil {
			t.Fatal(err)
		}
		if got := list(""); len(got) != 1 || got[0].Status != "in_progress" {
			t.Error("сохранение прежних прав сняло назначение")
		}
	}
	advance()
	if got := list(""); len(got) != 1 || got[0].Status != "open" || got[0].Refund.Status != "failed" || len(provider.calls) != calls+1 || provider.calls[calls].ProviderID != "test-"+failed.Key {
		t.Fatal("отказ при сверке заблокировал назначение")
	}
	if reassign {
		// У первого исполнителя уже есть неудачная сверка того же возврата.
		// На этот раз он только берет обращение, сверку запускает супервайзер.
		exec("UPDATE accounts SET permissions=JSON_ARRAY('view','edit','refund') WHERE id=?", actor)
		actions := "/staff/payment-cases/" + item.ID + "/actions"
		request("POST", actions, `{"action":"claim"}`, "take-again", 200, nil)
		queue := repository.Issuance{Accounts: b.Accounts}
		session, err := b.Accounts.Session(t.Context(), supervisor)
		if err != nil {
			t.Fatal(err)
		}
		for _, result := range []string{"canceled", "succeeded"} {
			calls = len(provider.calls)
			if _, err := queue.HandleCase(t.Context(), supervisor, session.OfflineBinding, "check-"+result, item.ID, "refund", false); err != nil {
				t.Fatal(err)
			}
			request("POST", path, body, "declined", 200, nil)
			provider.status = result
			advance()
			if len(provider.calls) != calls+1 || provider.calls[calls].ProviderID != "test-"+failed.Key {
				t.Fatal("повторная выплата вместо сверки")
			}
			var page repository.PaymentCases
			request("GET", "/staff/payment-cases", "", "", 200, &page)
			if len(page.Items) != 1 || page.Items[0].ID != item.ID || !page.Items[0].Mine || page.Items[0].Status != "in_progress" || page.Items[0].Resolved != (result == "succeeded") {
				t.Errorf("чужая сверка %s изменила назначение или потеряла результат: %+v", result, page.Items)
			}
		}
		request("POST", actions, `{"action":"close"}`, "finish", 200, nil)
		return
	}
	calls = len(provider.calls)
	for range 2 {
		var result repository.IssueCase
		request("POST", path, body, "retry", 200, &result)
		if result.ID != item.ID || result.Status != "in_progress" || result.Refund == nil || result.Refund.Status != "checking" {
			t.Fatal("сверка не назначена")
		}
	}
	exec("UPDATE accounts SET permissions=JSON_ARRAY('view','edit','refund') WHERE id=?", actor)
	request("POST", path, body, "parallel", 409, nil)
	request("POST", path, `{"action":"close"}`, "retry", 409, nil)
	provider.status = "succeeded"
	advance()
	if len(provider.calls) != calls+1 || provider.calls[calls].ProviderID != "test-"+failed.Key || provider.calls[calls].Key != failed.Key {
		t.Fatal("вместо чтения создан новый возврат")
	}
	if got := list(""); len(got) != 1 || got[0].Status != "closed" || got[0].Refund.Status != "confirmed" {
		t.Fatal("обращение не закрыто по результату сверки")
	}
	request("POST", path, body, "after", 409, nil)
	exec("UPDATE accounts SET role='user',permissions=JSON_ARRAY() WHERE id=?", actor)
	current := cancel("hotel", 200, "hotel")
	if current.RefundedKopecks != failed.Amount || len(current.Refunds) != 1 {
		t.Fatal("повторный возврат после сверки")
	}

	// Если внешний ID потерян и окно повторов истекло, ручной POST также запрещен.
	cancel("second", 200, order.GameServiceID)
	run()
	provider.status = ""
	advance()
	calls = len(provider.calls)
	exec(`UPDATE payment_refunds r JOIN payments p USING(payment_id)
 SET r.created_at=UTC_TIMESTAMP(6)-INTERVAL 24 HOUR WHERE p.order_id=? AND r.status='checking'`, id)
	advance()
	exec("UPDATE accounts SET role='manager',permissions=JSON_ARRAY('view','refund') WHERE id=?", actor)
	items = list("")
	if len(items) != 2 || items[0].ID >= items[1].ID {
		t.Fatal("ожидалось одно обращение на каждый возврат")
	}
	if rest := list(items[0].ID); len(rest) != 1 || rest[0].ID != items[1].ID {
		t.Fatal("повтор обращения после курсора")
	}
	for _, other := range items {
		if other.ID != item.ID {
			request("POST", "/staff/cases/"+other.ID+"/actions", body, "no-id", 409, nil)
		}
	}
	advance()
	if len(provider.calls) != calls {
		t.Fatal("повтор возврата без внешнего ID")
	}
	exec("UPDATE accounts SET role='user',permissions=JSON_ARRAY() WHERE id=?", actor)
}

// Ни истечение окна повторов платежа, ни неподтвержденное снятие
// резерва после отказа не требуют задания выписки или строки возврата.
func checkPaymentCases(t *testing.T, b repository.Billing, id string, request func(string, string, string, string, int, any)) {
	t.Helper()
	ctx := t.Context()
	var actor, payment string
	if err := b.DB.QueryRowContext(ctx, `SELECT t.account_id,p.payment_id FROM payments p
 JOIN account_trips t USING(order_id) WHERE p.order_id=?`, id).Scan(&actor, &payment); err != nil {
		t.Fatal(err)
	}
	exec := func(query string, value string) {
		t.Helper()
		if _, err := b.DB.ExecContext(ctx, query, value); err != nil {
			t.Fatal(err)
		}
	}
	request("GET", "/staff/cases", "", "", 403, nil)
	exec("UPDATE accounts SET role='manager', permissions=JSON_ARRAY('view') WHERE id=?", actor)
	defer exec("UPDATE accounts SET role='user',permissions=JSON_ARRAY() WHERE id=?", actor)
	verify := func(reasons ...string) {
		t.Helper()
		var page repository.Cases
		request("GET", "/staff/cases", "", "", 200, &page)
		var found []string
		for _, item := range page.Items {
			if item.Order != id {
				continue
			}
			if item.Payment == nil || item.Payment.PaymentID != payment || item.ID == "" || item.Status != "open" || item.Refund != nil || item.Service != "" || item.Deadline != nil {
				t.Fatal("неверная карточка платежного обращения")
			}
			found = append(found, item.Payment.Reason)
		}
		slices.Sort(found)
		if !slices.Equal(found, reasons) {
			t.Fatalf("причины обращений %v, ожидалось %v", found, reasons)
		}
	}
	verify("unknown_operation")
	exec("UPDATE payments SET status='failed' WHERE payment_id=?", payment)
	exec("UPDATE checkout_holds SET state='releasing' WHERE order_id=? AND state='held'", id)
	for range 2 {
		if err := b.ReconcilePayments(ctx); err != nil {
			t.Fatal(err)
		}
	}
	verify("release_unknown", "unknown_operation")
}
