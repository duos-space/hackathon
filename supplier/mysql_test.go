package supplier

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"sync"
	"testing"
	"time"
)

type client struct {
	t   *testing.T
	url string
}

func (c client) request(method, path, fault string, body, out any, status int) {
	c.t.Helper()
	c.authorized("test", method, path, fault, body, out, status)
}

func (c client) authorized(token, method, path, fault string, body, out any, status int) {
	c.t.Helper()
	data, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	r, err := http.NewRequest(method, c.url+path, bytes.NewReader(data))
	if err != nil {
		c.t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	r.Header.Set("X-Demo-Fault", fault)
	resp, err := http.DefaultClient.Do(r)
	if fault == "lost" && errors.Is(err, io.EOF) {
		return
	}
	if err != nil {
		c.t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != status {
		c.t.Fatalf("%s %s: got %d want %d", method, path, resp.StatusCode, status)
	}
	if out != nil {
		if err := json.NewDecoder(resp.Body).Decode(out); err != nil {
			c.t.Fatal(err)
		}
	}
}

func (c client) inventory(scenario string) Inventory {
	c.t.Helper()
	var inv Inventory
	if scenario == "" {
		c.request("GET", "", "", nil, &inv, 200)
	} else {
		c.authorized("operator", "PUT", "/scenario", "", map[string]string{"scenario": scenario}, &inv, 200)
	}
	return inv
}

func (c client) send(key, fault string, cmd *Command, status int) Booking {
	c.t.Helper()
	var b Booking
	method := "POST"
	if cmd == nil {
		method = "GET"
	}
	token := "test"
	if fault != "" {
		token = "operator"
	}
	c.authorized(token, method, "/operations/"+key, fault, cmd, &b, status)
	return b
}

type demoOffer struct {
	RouteID  string `json:"routeId"`
	DateFrom string `json:"dateFrom"`
	DateTo   string `json:"dateTo"`
	AdultRub int    `json:"adultPriceRub"`
	ChildRub int    `json:"childPriceRub"`
}

func (o demoOffer) groupKopecks(adults, children int) int {
	return 100 * (adults*o.AdultRub + children*o.ChildRub)
}

func demoOffers(t *testing.T) map[string]demoOffer {
	t.Helper()
	data, err := os.ReadFile("../backend/internal/catalog/data/demo-v2.json")
	if err != nil {
		t.Fatal(err)
	}
	var catalog struct {
		Offers []demoOffer `json:"offers"`
	}
	if err := json.Unmarshal(data, &catalog); err != nil {
		t.Fatal(err)
	}
	byRoute := make(map[string]demoOffer, len(catalog.Offers))
	for _, offer := range catalog.Offers {
		if _, exists := byRoute[offer.RouteID]; exists || offer.RouteID == "" || offer.AdultRub <= 0 || offer.ChildRub <= 0 {
			t.Fatalf("некорректный или повторный тариф demo-v2 для %q", offer.RouteID)
		}
		byRoute[offer.RouteID] = offer
	}
	return byRoute
}

func TestMySQL(t *testing.T) {
	if os.Getenv("SUPPLIER_INTEGRATION") != "1" {
		t.Skip("нужна отдельная БД поставщика")
	}
	offers := demoOffers(t)
	db, err := Open("127.0.0.1:33353", os.Getenv("SUPPLIER_DB_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := store{db, time.Now}
	server := httptest.NewServer(s.handler("test", "operator"))
	defer server.Close()
	for _, tc := range []struct {
		id, city, access string
	}{
		{"rail-north", "Ярославль", "early"},
		{"rail-south", "Тула", "boarding"},
		{"rail-east", "Владимир", "immediate"},
	} {
		t.Run(tc.id, func(t *testing.T) {
			c := client{t, server.URL + "/v1/routes/" + tc.id}
			prefix := fmt.Sprintf("test-%d-", time.Now().UnixNano())
			key := prefix + "reserve"
			base := c.inventory("normal")
			if base.City != tc.city || base.Access != tc.access || !base.Demo {
				t.Fatal("маршрут")
			}
			offer, ok := offers[tc.id]
			if !ok {
				t.Fatalf("нет предложения demo-v2 для %s", tc.id)
			}
			checkCatalogPrices(t, c.url, base, offer)
			price := c.inventory("price")
			if price.Adult <= base.Adult {
				t.Fatal("тариф")
			}
			cmd := group(base.Version)
			c.send(key, "", &cmd, 409)
			for _, fault := range []string{"seat", "room"} {
				inv := c.inventory(fault)
				cmd.Version = inv.Version
				c.send(key, "", &cmd, 409)
				if !reflect.DeepEqual(inv, c.inventory("")) {
					t.Fatal("частичный резерв")
				}
			}
			base = c.inventory("normal")
			cmd.Version = base.Version
			c.send(key, "lost", &cmd, 0)
			// Новый обработчик не имеет локальной копии состояния.
			restarted := httptest.NewServer(Handler(db, "test", "operator"))
			defer restarted.Close()
			c.url = restarted.URL + "/v1/routes/" + tc.id
			b := c.send(key, "", nil, 200)
			if b.ID != key || len(b.Services) != 4 || !reflect.DeepEqual(b, c.send(key, "", &cmd, 200)) {
				t.Fatal("повтор брони")
			}
			cmd.Hotel = false
			c.send(key, "", &cmd, 409)
			total := 1000 // Сбор Туту сверх тарифа из контракта заказа.
			for _, svc := range b.Services {
				total += svc.Price
			}
			if want := offer.groupKopecks(2, 1); total != want {
				t.Fatalf("резерв %d, каталог %d", total, want)
			}
			full := c.inventory("")
			for _, leg := range full.Segments {
				if len(leg.Adult)+len(leg.Child) != 0 {
					t.Fatal("свободное место")
				}
			}
			if full.Nights[0].Available || full.Nights[1].Available {
				t.Fatal("свободная ночь")
			}
			issue := Command{Action: "issue", BookingID: key, ServiceID: "ticket-a1"}
			c.send(prefix+"issue", "refuse", &issue, 503)
			c.send(prefix+"issue", "", nil, 404)
			remind := Command{Action: "remind", BookingID: key, ServiceID: "ticket-a1"}
			c.send(prefix+"remind", "", &remind, 200)
			c.send(prefix+"remind", "", &remind, 200)
			hotel := Command{Action: "issue", BookingID: key, ServiceID: "hotel"}
			b = c.send(prefix+"hotel", "", &hotel, 200)
			if len(b.Services[0].Reminders) != 1 || b.Services[0].Status != "reserved" || b.Services[3].Status != "booked" {
				t.Fatal("частичная выписка")
			}
			c.inventory("price")
			c.send(prefix+"issue", "lost", &issue, 0)
			b = c.send(prefix+"issue", "", nil, 200)
			if b.Services[0].Status != "issued" || b.Services[0].Documents[0].Version != 1 || !reflect.DeepEqual(b, c.send(prefix+"issue", "", &issue, 200)) {
				t.Fatal("повтор выписки")
			}
			board := Command{Action: "board", ServiceID: "ticket-a1", BookingID: key, SegmentID: "leg-1"}
			b = c.send(prefix+"board", "", &board, 200)
			if b.Services[0].Segments[0].BoardingAt == nil {
				t.Fatal("нет посадки")
			}
			exchange := Command{Action: "exchange", BookingID: key, ServiceID: "ticket-a1"}
			c.send(prefix+"exchange", "lost", &exchange, 0)
			b = c.send(prefix+"exchange", "", &exchange, 200)
			if b.Services[0].Documents[0].Version != 2 || b.Services[0].Segments[0].BoardingAt != nil ||
				!reflect.DeepEqual(b, c.send(prefix+"issue", "", nil, 200)) {
				t.Fatal("повтор после обрыва ответа изменил версию или сохранил прежнюю посадку")
			}
			for _, svc := range b.Services {
				cancel := Command{Action: "cancel", BookingID: key, ServiceID: svc.ID}
				c.send(prefix+"cancel-"+svc.ID, "", &cancel, 200)
				c.send(prefix+"cancel-"+svc.ID, "", &cancel, 200)
			}
			b = c.send(prefix+"issue", "", &issue, 200)
			for _, svc := range b.Services {
				if svc.Status != "cancelled" || len(svc.Documents) != 0 {
					t.Fatal("отмена")
				}
			}
			restored := c.inventory("normal")
			if restored.Version <= base.Version {
				t.Fatal("версия условий")
			}
			base.Version = restored.Version
			if !reflect.DeepEqual(base, restored) {
				t.Fatal("остаток после отмены")
			}
		})
	}
	t.Run("scenario-permission", func(t *testing.T) {
		c := client{t, server.URL + "/v1/routes/rail-north"}
		before := c.inventory("normal")
		c.request("GET", "/operations/unknown", "delay", nil, nil, 403)
		c.request("PUT", "/scenario", "", map[string]string{"scenario": "seat"}, nil, 403)
		if after := c.inventory(""); !reflect.DeepEqual(before, after) {
			t.Fatal("запрет смены сценария не сохранил условия")
		}
	})
	t.Run("incomplete-before-first-issue", func(t *testing.T) {
		c := client{t, server.URL + "/v1/routes/rail-south"}
		prefix := fmt.Sprintf("partial-%d-", time.Now().UnixNano())
		cmd := Command{Action: "reserve", Version: c.inventory("").Version, Passengers: []string{"a1"}, Hotel: true}
		b := c.send(prefix+"reserve", "", &cmd, 200)
		defer c.send(prefix+"release", "", &Command{Action: "cancel", BookingID: b.ID, ServiceID: "ticket-a1"}, 200)
		c.send(prefix+"cancel", "", &Command{Action: "cancel", BookingID: b.ID, ServiceID: "hotel"}, 200)
		c.send(prefix+"late", "", &Command{Action: "issue", BookingID: b.ID, ServiceID: "ticket-a1"}, 409)
		c.send(prefix+"late", "", nil, 404)
		ticket := c.send(b.ID, "", nil, 200).Services[0]
		if ticket.Status != "reserved" || ticket.Number != "" || len(ticket.Documents) != 0 {
			t.Fatal("выписан неполный комплект")
		}
	})
	t.Run("paid-cancel-during-issue", func(t *testing.T) {
		const route = "rail-south"
		c := client{t, server.URL + "/v1/routes/" + route}
		prefix := fmt.Sprintf("paid-%d-", time.Now().UnixNano())
		cmd := Command{Action: "reserve", Version: c.inventory("").Version, Passengers: []string{"a1"}, Hotel: true}
		b := c.send(prefix+"reserve", "", &cmd, 200)
		for _, item := range b.Services {
			defer c.send(prefix+"cleanup-"+item.ID, "", &Command{Action: "cancel", BookingID: b.ID, ServiceID: item.ID}, 200)
		}
		issue := Command{Action: "issue", BookingID: b.ID, ServiceID: "hotel"}
		cancel := Command{Action: "cancelPaid", Version: b.Version, BookingID: b.ID, ServiceID: "hotel"}
		result := make(chan error, 1)
		go func() {
			_, err := s.operation(t.Context(), route, prefix+"issue", &issue, false)
			result <- err
		}()
		c.send(prefix+"cancel", "lost", &cancel, 0)
		if err := <-result; err != nil && err != errState {
			t.Fatal(err)
		}
		replay := c.send(prefix+"cancel", "", &cancel, 200)
		if replay.Services[1].Status != "cancelled" || len(replay.Services[1].Documents) > 0 || !replay.Services[1].PaidCancellation {
			t.Fatal("не подтвержден отзыв ваучера")
		}
		c.send(prefix+"late", "", &issue, 409)
		ticket := c.send(prefix+"ticket", "", &Command{Action: "issue", BookingID: b.ID, ServiceID: "ticket-a1"}, 200)
		if ticket.Services[0].Status != "issued" || ticket.Services[1].Status != "cancelled" {
			t.Fatal("отмена отеля заблокировала билет")
		}
	})
	t.Run("delay", func(t *testing.T) {
		c := client{t, server.URL + "/v1/routes/rail-south"}
		start := time.Now()
		c.send("unknown", "delay", nil, 404)
		if time.Since(start) < 6*time.Second {
			t.Fatal("ответ до тайм-аута клиента")
		}
	})
	t.Run("change-before-first-issue", func(t *testing.T) {
		c := client{t, server.URL + "/v1/routes/rail-east"}
		prefix := fmt.Sprintf("change-%d-", time.Now().UnixNano())
		inv := c.inventory("normal")
		cmd := Command{Action: "reserve", Version: inv.Version, Passengers: []string{"a1"}}
		b := c.send(prefix+"reserve", "", &cmd, 200)
		c.inventory("price")
		issue := Command{Action: "issue", BookingID: b.ID, ServiceID: "ticket-a1"}
		var result struct{ Code string }
		c.request("POST", "/operations/"+prefix+"issue", "", issue, &result, 409)
		if result.Code != "quote_changed" {
			t.Fatal(result.Code)
		}
		after := c.send(prefix+"reserve", "", nil, 200)
		for _, service := range after.Services {
			if service.Status != "cancelled" || service.Number != "" || len(service.Documents) > 0 {
				t.Fatal("сохранен резерв измененного заказа")
			}
		}
		cancel := Command{Action: "cancel", BookingID: b.ID, ServiceID: "ticket-a1"}
		c.send(prefix+"cancel", "", &cancel, 200)
		c.inventory("normal")
	})
	t.Run("concurrent", func(t *testing.T) {
		ctx := t.Context()
		const route = "rail-north"
		base, err := s.query(ctx, route, "")
		if err != nil {
			t.Fatal(err)
		}
		cmd := group(base.Version)
		prefix := fmt.Sprintf("parallel-%d-", time.Now().UnixNano())
		var wg sync.WaitGroup
		winners := make(chan string, 8)
		for i := range 8 {
			wg.Add(1)
			go func() {
				defer wg.Done()
				b, err := s.operation(ctx, route, fmt.Sprint(prefix, i%2), &cmd, false)
				if err == nil {
					winners <- b.ID
				} else if err != errUnavailable {
					t.Error(err)
				}
			}()
		}
		wg.Wait()
		close(winners)
		if len(winners) != 4 {
			t.Fatalf("успешных запросов %d", len(winners))
		}
		id := <-winners
		for k := range winners {
			if id != k {
				t.Fatal("двойная бронь")
			}
		}
		b, err := s.operation(ctx, route, id, nil, false)
		if err != nil {
			t.Fatal(err)
		}
		future := store{db, func() time.Time { return b.ExpiresAt }}
		issue := Command{Action: "issue", BookingID: id, ServiceID: "ticket-a1"}
		if _, err := future.operation(ctx, route, prefix+"late", &issue, false); err != errState {
			t.Fatal(err)
		}
		if inv, err := future.query(ctx, route, ""); err != nil || !reflect.DeepEqual(inv, base) {
			t.Fatal("просроченная бронь", err)
		}
		for _, svc := range b.Services {
			cancel := Command{Action: "cancel", BookingID: id, ServiceID: svc.ID}
			if _, err := s.operation(ctx, route, prefix+"cancel-"+svc.ID, &cancel, false); err != nil {
				t.Fatal(err)
			}
		}
	})
}

// Сравниваем итог по тарифам demo-v2 с предложением и фактическим резервом.
func checkCatalogPrices(t *testing.T, url string, inv Inventory, offer demoOffer) {
	t.Helper()
	for _, group := range []struct {
		adults, children int
		passengers       []string
	}{
		{1, 0, []string{"a1"}},
		{1, 1, []string{"a3", "a2"}},
		{2, 0, []string{"a1", "a2"}},
		{2, 1, []string{"a1", "a2", "a3"}},
	} {
		t.Run(fmt.Sprintf("%d+%d", group.adults, group.children), func(t *testing.T) {
			c := client{t, url}
			prefix := fmt.Sprintf("rate-%d-", time.Now().UnixNano())
			cmd := Command{Action: "reserve", Version: inv.Version, Passengers: group.passengers, Hotel: true}
			b := c.send(prefix+"reserve", "", &cmd, 200)
			for _, s := range b.Services {
				defer c.send(prefix+s.ID, "", &Command{Action: "cancel", BookingID: b.ID, ServiceID: s.ID}, 200)
			}
			rate := 0
			for _, r := range inv.NightRates {
				if r.Adults == group.adults && r.Children == group.children {
					rate = r.Price
				}
			}
			want := offer.groupKopecks(group.adults, group.children)
			quote := group.adults*inv.Adult + group.children*inv.Child + rate*len(inv.Nights) + 1000
			actual := 1000
			for _, s := range b.Services {
				actual += s.Price
				for _, night := range s.Nights {
					if night.Price != rate {
						t.Errorf("ночь %s: %d вместо %d", night.Date, night.Price, rate)
					}
				}
			}
			if rate <= 0 || quote != want || actual != want {
				t.Fatalf("тариф %d, подбор %d, резерв %d, каталог %d", rate, quote, actual, want)
			}
		})
	}
}
