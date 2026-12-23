package notification

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"
)

type transportFunc func(*http.Request) (*http.Response, error)

func (f transportFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSandboxCredentials(t *testing.T) {
	if p, err := TestTwilio("", ""); err != nil || p != nil {
		t.Fatal("must default to offline")
	}
	for _, account := range []string{"", "invalid", "AC/../account"} {
		if _, err := TestTwilio(account, "placeholder"); err == nil {
			t.Fatal("invalid account")
		}
	}
}

func TestTwilioSandbox(t *testing.T) {
	const action = "Ответить менеджеру в заказе до 24.12.2026 08:00:00 UTC"
	account := "AC" + strings.Repeat("0", 32)
	for _, test := range []struct {
		channel      string
		code         int
		status, want string
	}{
		{"sms", 201, "queued", "accepted"},
		{"sms", 201, "delivered", "delivered"},
		{"sms", 201, "unexpected", "unknown"},
		{"sms", 201, "undelivered", "failed"},
		{"sms", 400, "", "failed"},
		{"sms", 503, "", "unknown"},
		{"sms", 0, "", "unknown"},
		{"call", 201, "queued", "accepted"},
	} {
		t.Run(fmt.Sprintf("%s-%d-%s", test.channel, test.code, test.status), func(t *testing.T) {
			provider, err := TestTwilio(account, "placeholder")
			if err != nil {
				t.Fatal(err)
			}
			p := provider.(testTwilio)
			count := 0
			p.transport = transportFunc(func(r *http.Request) (*http.Response, error) {
				count++
				resource, prefix := "Messages", "SM"
				if test.channel == "call" {
					resource, prefix = "Calls", "CA"
				}
				user, _, ok := r.BasicAuth()
				if !ok || user != account || r.Method != "POST" || r.URL.String() != "https://api.twilio.com/2010-04-01/Accounts/"+account+"/"+resource+".json" {
					t.Fatal("endpoint")
				}
				if err := r.ParseForm(); err != nil {
					t.Fatal(err)
				}
				if len(r.PostForm) != 3 || r.PostForm.Get("From") != "+15005550006" || r.PostForm.Get("To") != demoPhone {
					t.Fatal("unexpected fields")
				}
				if test.channel == "sms" && r.PostForm.Get("Body") != action || test.channel == "call" && r.PostForm.Get("Url") != "https://demo.twilio.com/docs/voice.xml" {
					t.Fatal("payload")
				}
				if test.code == 0 {
					return nil, errors.New("timeout")
				}
				body := fmt.Sprintf(`{"sid":"%s","status":"%s"}`, prefix+strings.Repeat("0", 32), test.status)
				return &http.Response{StatusCode: test.code, Body: io.NopCloser(strings.NewReader(body))}, nil
			})
			got := p.Send(t.Context(), test.channel, demoPhone, action)
			if got.Status != test.want || count != 1 {
				t.Fatal(got.Status, count)
			}
			for _, phone := range []string{"", "+77000000000", "+7900000000", "+79000000000x"} {
				if p.Send(t.Context(), test.channel, phone, action).Status != "failed" || count != 1 {
					t.Fatal("invalid phone passed")
				}
			}
		})
	}
}

func TestEventValidation(t *testing.T) {
	e := Event{OrderID: "o", RecipientID: "r", EventID: "n", OccurredAt: time.Now()}
	urgent := map[string]bool{"delay": true, "rescheduled": true, "flight_cancelled": true, "ticket_problem": true, "reply_required": true}
	for code, tmpl := range templates {
		e.Type, e.ServiceID, e.Deadline = code, "", time.Time{}
		if code == "waiting" {
			if e.valid() {
				t.Fatal("missing service")
			}
			e.ServiceID = "s"
		}
		if urgent[code] {
			if e.valid() {
				t.Fatal("missing deadline")
			}
			e.Deadline = e.OccurredAt
			if e.valid() {
				t.Fatal("deadline must follow event")
			}
			e.Deadline = e.OccurredAt.Add(time.Hour)
		}
		if !e.valid() || tmpl.urgent != urgent[code] {
			t.Fatal(code)
		}
	}
	e.Type, e.ServiceID, e.Deadline = "paid", "s", time.Time{}
	if e.valid() {
		t.Fatal("extra service")
	}
	e.Type, e.ServiceID = "arbitrary text", ""
	if !errors.Is(Record(context.Background(), nil, e), ErrInvalid) {
		t.Fatal("unknown event")
	}
}
