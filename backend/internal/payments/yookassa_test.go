package payments

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

const (
	testShop   = "123"
	testReturn = "https://trip.example/return"
	testSecret = "test_dummy"
	key        = "0123456789abcdef0123456789abcdef"
	form       = "https://yoomoney.ru/api-pages/v2/payment-confirm/epl?orderId=pay-1"
	metadata   = `{"operation_id":"` + key + `","order_id":"order-1","quote_version":"3"}`
	pending    = `{"id":"pay-1","status":"pending","amount":{"value":"101.01","currency":"RUB"},
	"test":true,"paid":false,"recipient":{"account_id":"123"},"metadata":` + metadata + `,
	"confirmation":{"type":"redirect","confirmation_url":"` + form + `"}}`
	paid = `{"id":"pay-1","status":"succeeded","amount":{"value":"101.01","currency":"RUB"},
	"test":true,"paid":true,"recipient":{"account_id":"123"},"metadata":` + metadata + `}`
	refunded = `{"id":"refund-2","status":"succeeded","payment_id":"pay-1",
	"amount":{"value":"100","currency":"RUB"},"metadata":` + metadata + `}`
)

type transport func(*http.Request) (*http.Response, error)

func (f transport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func provider(t *testing.T, f transport) Provider {
	t.Helper()
	p, err := New(testShop, testSecret, testReturn)
	if err != nil {
		t.Fatal(err)
	}
	p.(*yookassa).client.Transport = f
	return p
}

func response(body string) *http.Response {
	return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}
}

func payment() Operation {
	return Operation{Key: key, OrderID: "order-1", Version: 3, Amount: 10101}
}

func TestNew(t *testing.T) {
	if p, err := New("", "", ""); p != nil || err != nil {
		t.Fatal("expected disabled provider")
	}
	for _, tc := range [][3]string{
		{"", testSecret, testReturn}, {"1:2", testSecret, testReturn}, {testShop, "", testReturn},
		{testShop, "live_dummy", testReturn}, {testShop, "test_", testReturn}, {testShop, testSecret, ""},
		{testShop, testSecret, "http://trip.example"}, {testShop, testSecret, "https://user@trip.example"},
		{testShop, testSecret, "http://localhost.invalid"}, {testShop, testSecret, "javascript:alert(1)"},
	} {
		p, err := New(tc[0], tc[1], tc[2])
		if p != nil || err == nil || strings.Contains(err.Error(), testSecret) {
			t.Fatal("unsafe configuration")
		}
	}
	if _, err := New(testShop, testSecret, "http://127.0.0.1:8080/"); err != nil {
		t.Fatal(err)
	}
}

func TestSyncPaymentAndRefund(t *testing.T) {
	for _, tc := range []struct {
		name, paymentID, path, post, get, payload string
		want                                      Result
	}{
		{"redirect", "", "payments", pending, "",
			`{"amount":{"value":"101.01","currency":"RUB"},"capture":true,"metadata":` + metadata + `,
			"confirmation":{"type":"redirect","return_url":"` + testReturn + `"}}`,
			Result{"pay-1", "pending", form}},
		{"capture", "", "payments", paid, paid,
			`{"amount":{"value":"101.01","currency":"RUB"},"capture":true,"metadata":` + metadata + `,
			"confirmation":{"type":"redirect","return_url":"` + testReturn + `"}}`,
			Result{"pay-1", "succeeded", ""}},
		{"refund", "pay-1", "refunds", refunded, refunded,
			`{"amount":{"value":"100.00","currency":"RUB"},"payment_id":"pay-1","metadata":` + metadata + `}`,
			Result{"refund-2", "succeeded", ""}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			o := payment()
			o.PaymentID = tc.paymentID
			if o.PaymentID != "" {
				o.Amount = 10000
			}
			calls := 0
			p := provider(t, func(r *http.Request) (*http.Response, error) {
				calls++
				user, pass, ok := r.BasicAuth()
				if !ok || user != testShop || pass != testSecret || r.URL.Scheme != "https" || r.URL.Host != "api.yookassa.ru" {
					t.Fatal("incorrect destination or authentication")
				}
				path := "/v3/" + tc.path
				if calls == 1 {
					if r.Method != "POST" || r.URL.Path != path || r.Header.Get("Idempotence-Key") != key || r.Header.Get("Content-Type") != "application/json" {
						t.Fatal("incorrect POST")
					}
					defer r.Body.Close()
					var got, want map[string]any
					if json.NewDecoder(r.Body).Decode(&got) != nil || json.Unmarshal([]byte(tc.payload), &want) != nil || !reflect.DeepEqual(got, want) {
						t.Fatal("incorrect POST body")
					}
					return response(tc.post), nil
				}
				if calls != 2 || r.Method != "GET" || r.URL.Path != path+"/"+tc.want.ID || r.Header.Get("Idempotence-Key") != "" {
					t.Fatal("incorrect verification")
				}
				return response(tc.get), nil
			})
			res, err := p.Sync(t.Context(), o)
			if tc.get != "" {
				if err != nil || res != (Result{ID: tc.want.ID, Status: "checking"}) || calls != 1 {
					t.Fatal("окончательный статус до сверки или потеря идентификатора")
				}
				o.ProviderID = res.ID
				res, err = p.Sync(t.Context(), o)
			}
			if err != nil || res != tc.want || (calls == 2) != (tc.get != "") {
				t.Fatalf("unexpected sync result %v, %v, calls=%d", res, err, calls)
			}
		})
	}
}

func TestSyncRejectsWrongOperation(t *testing.T) {
	for _, tc := range []struct{ body, from, to string }{
		{paid, "pay-1", "pay-2"}, {paid, "101.01", "101.00"}, {paid, "101.01", "101.01001"},
		{paid, "RUB", "USD"}, {paid, "order-1", "order-2"}, {paid, key, "wrong"}, {paid, `"3"`, `"4"`},
		{paid, `"test":true`, `"test":false`}, {paid, `"paid":true`, `"paid":false`}, {paid, `"123"`, `"456"`},
		{paid, "succeeded", "unknown"}, {pending, "yoomoney.ru", "yoomoney.ru.evil.example"},
		{pending, "https://", "http://"}, {pending, "orderId=pay-1", "orderId=pay-2"},
		{pending, "/api-pages/v2/payment-confirm/epl", "/untrusted"},
		{refunded, "pay-1", "pay-3"}, {refunded, key, "wrong"}, {refunded, "100", "101"},
		{paid, "}", "!"}, {paid, "succeeded", strings.Repeat("x", 65536)},
	} {
		o := payment()
		o.ProviderID = "pay-1"
		if tc.body == refunded {
			o.Amount, o.ProviderID, o.PaymentID = 10000, "refund-2", "pay-1"
		}
		p := provider(t, func(r *http.Request) (*http.Response, error) {
			if r.Method != "GET" {
				t.Fatal("recreated existing operation")
			}
			return response(strings.Replace(tc.body, tc.from, tc.to, 1)), nil
		})
		if got, err := p.Sync(t.Context(), o); err == nil || got != (Result{}) {
			t.Fatalf("accepted changed %s", tc.from)
		}
	}
}

func TestSyncCreationRejected(t *testing.T) {
	const invalid = `{"type":"error","code":"invalid_request","description":"` + testSecret + `"}`
	get, refund := payment(), payment()
	get.ProviderID = "pay-1"
	refund.PaymentID = "pay-1"
	for _, tc := range []struct {
		name   string
		op     Operation
		status int
		body   string
		want   error
	}{
		{"invalid", payment(), 400, invalid, ErrCreationRejected},
		{"credentials", payment(), 401, `{"type":"error","code":"invalid_credentials"}`, ErrCreationRejected},
		{"forbidden", payment(), 403, `{"type":"error","code":"forbidden"}`, ErrCreationRejected},
		{"lookup", get, 400, invalid, errUnverified},
		{"refund", refund, 400, invalid, errUnverified},
		{"wrong-code", payment(), 401, invalid, errUnverified},
		{"unknown-code", payment(), 400, `{"type":"error","code":"unknown"}`, errUnverified},
		{"wrong-type", payment(), 400, `{"type":"payment","code":"invalid_request"}`, errUnverified},
		{"malformed", payment(), 400, invalid + "!", errUnverified},
		{"oversized", payment(), 400, invalid + strings.Repeat(" ", 64<<10), errUnverified},
		{"rate-limit", payment(), 429, `{"type":"error","code":"too_many_requests"}`, errUnverified},
		{"internal", payment(), 500, `{"type":"error","code":"internal_server_error"}`, errUnverified},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := provider(t, func(r *http.Request) (*http.Response, error) {
				if r.Body != nil {
					r.Body.Close()
				}
				resp := response(tc.body)
				resp.StatusCode = tc.status
				return resp, nil
			})
			got, err := p.Sync(t.Context(), tc.op)
			if got != (Result{}) || !errors.Is(err, tc.want) || strings.Contains(err.Error(), testSecret) {
				t.Fatal("ошибка классификации ответа ЮKassa или утечка данных")
			}
		})
	}
}

func TestSyncUncertainAndCanceled(t *testing.T) {
	o := payment()
	calls := 0
	p := provider(t, func(r *http.Request) (*http.Response, error) {
		calls++
		if calls == 1 {
			r.Body.Close()
			return response(paid), nil
		}
		if r.Method != "GET" {
			t.Fatal("expected GET")
		}
		switch calls {
		case 2:
			return nil, errors.New("network failure")
		case 3:
			return &http.Response{StatusCode: 503, Body: io.NopCloser(strings.NewReader(testSecret))}, nil
		case 4:
			return &http.Response{StatusCode: 307, Header: http.Header{"Location": {"https://other.example"}}, Body: http.NoBody}, nil
		default:
			return response(strings.Replace(pending, "pending", "canceled", 1)), nil
		}
	})
	created, err := p.Sync(t.Context(), o)
	if err != nil || created != (Result{ID: "pay-1", Status: "checking"}) {
		t.Fatal("идентификатор создания потерян")
	}
	o.ProviderID = created.ID
	for i := 0; i < 3; i++ {
		if got, err := p.Sync(t.Context(), o); err == nil || got != (Result{}) || strings.Contains(err.Error(), testSecret) {
			t.Fatal("unverified success or leaked secret")
		}
	}
	if got, err := p.Sync(t.Context(), o); err != nil || got != (Result{"pay-1", "canceled", ""}) || calls != 5 {
		t.Fatal("expected cancellation")
	}
}

func TestSyncRetriesWithOriginalKey(t *testing.T) {
	var first string
	p := provider(t, func(r *http.Request) (*http.Response, error) {
		if r.Method != "POST" || r.Header.Get("Idempotence-Key") != key {
			t.Fatal("missing idempotency key")
		}
		defer r.Body.Close()
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		if first == "" {
			first = string(b)
			return nil, errors.New("lost response")
		}
		if string(b) != first {
			t.Fatal("changed request on retry")
		}
		return response(pending), nil
	})
	if _, err := p.Sync(t.Context(), payment()); err == nil {
		t.Fatal("accepted lost response")
	}
	if got, err := p.Sync(t.Context(), payment()); err != nil || got.URL != form {
		t.Fatal("retry failed")
	}
}

func TestSyncInvalidInput(t *testing.T) {
	p := provider(t, func(*http.Request) (*http.Response, error) { t.Fatal("sent invalid request"); return nil, nil })
	for _, modify := range []func(*Operation){
		func(o *Operation) { o.Key = "not-a-key" }, func(o *Operation) { o.OrderID = "" },
		func(o *Operation) { o.ProviderID = "../payments" }, func(o *Operation) { o.PaymentID = "invalid?path" },
		func(o *Operation) { o.Version = 0 }, func(o *Operation) { o.Amount = 0 }, func(o *Operation) { o.Amount = 1 << 53 },
	} {
		o := payment()
		modify(&o)
		if _, err := p.Sync(t.Context(), o); err == nil {
			t.Fatal("accepted invalid parameters")
		}
	}
}

func TestCheckoutForm(t *testing.T) {
	data := strings.Replace(pending, "/api-pages/v2/payment-confirm/epl", "/checkout/payments/v2/contract", 1)
	p := provider(t, func(*http.Request) (*http.Response, error) { return response(data), nil })
	result, err := p.Sync(t.Context(), payment())
	if err != nil || result.URL != "https://yoomoney.ru/checkout/payments/v2/contract?orderId=pay-1" {
		t.Fatal("недоступна форма подтверждения", err)
	}
}
