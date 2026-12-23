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
	data, err := json.Marshal(body)
	if err != nil {
		c.t.Fatal(err)
	}
	r, err := http.NewRequest(method, c.url+path, bytes.NewReader(data))
	if err != nil {
		c.t.Fatal(err)
	}
	r.Header.Set("Authorization", "Bearer test")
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
		c.request("PUT", "/scenario", "", map[string]string{"scenario": scenario}, &inv, 200)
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
	c.request(method, "/operations/"+key, fault, cmd, &b, status)
	return b
}

func TestMySQL(t *testing.T) {
	if os.Getenv("SUPPLIER_INTEGRATION") != "1" {
		t.Skip("нужна отдельная БД поставщика")
	}
	db, err := Open("127.0.0.1:33353", os.Getenv("SUPPLIER_DB_PASSWORD"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	s := store{db, time.Now}
	server := httptest.NewServer(s.handler("test"))
	defer server.Close()
	for _, tc := range []struct {
		id, city, access string
		total            int
	}{
		{"rail-north", "Ярославль", "early", 900000},
		{"rail-south", "Тула", "boarding", 600000},
		{"rail-east", "Владимир", "immediate", 1200000},
	} {
		t.Run(tc.id, func(t *testing.T) {
			c := client{t, server.URL + "/v1/routes/" + tc.id}
			prefix := fmt.Sprintf("test-%d-", time.Now().UnixNano())
			key := prefix + "reserve"
			base := c.inventory("normal")
			if base.City != tc.city || base.Access != tc.access || !base.Demo {
				t.Fatal("маршрут")
			}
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
			restarted := httptest.NewServer(Handler(db, "test"))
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
			if total != tc.total {
				t.Fatal(total)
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
