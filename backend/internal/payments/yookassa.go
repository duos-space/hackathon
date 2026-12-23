// Package payments сверяет операции тестового магазина ЮKassa.
package payments

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Operation хранит сумму в копейках. PaymentID для возврата указывает на
// подтвержденный тестовый платеж. ProviderID заполняется после создания.
type Operation struct {
	Key, OrderID, ProviderID, PaymentID string
	Version                             uint64
	Amount                              int64
}

type Result struct {
	ID, Status, URL string
}

type Provider interface {
	Sync(context.Context, Operation) (Result, error)
	FindPayment(context.Context, Operation, time.Time) (string, error)
}

type yookassa struct {
	shop, secret, returnURL string
	client                  http.Client
}

// ErrCreationRejected относится только к текущему POST создания платежа.
// Отказ при повторе не исключает успех предыдущего запроса с тем же ключом.
var ErrCreationRejected = errors.New("ЮKassa отклонила запрос создания платежа")

var (
	shopIDPattern = regexp.MustCompile(`^[0-9]+$`)
	keyPattern    = regexp.MustCompile(`^[0-9a-f]{32}$`)
	idPattern     = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	errUnverified = errors.New("не удалось подтвердить операцию ЮKassa")
)

// New не включает платежи без конфигурации тестового магазина.
func New(shopID, secret, returnURL string) (Provider, error) {
	if shopID == "" && secret == "" && returnURL == "" {
		return nil, nil
	}
	if !shopIDPattern.MatchString(shopID) || !strings.HasPrefix(secret, "test_") || len(secret) == len("test_") ||
		strings.ContainsAny(secret, " \r\n\t") || !validReturnURL(returnURL) {
		return nil, errors.New("проверьте настройки тестового магазина ЮKassa")
	}
	return &yookassa{
		shop: shopID, secret: secret, returnURL: returnURL,
		client: http.Client{
			Timeout:       5 * time.Second,
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}, nil
}

func validReturnURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || len(raw) > 2048 {
		return false
	}
	local := u.Hostname() == "localhost" || u.Hostname() == "127.0.0.1" || u.Hostname() == "::1"
	return u.Scheme == "https" || u.Scheme == "http" && local
}

type amount struct {
	Value    string `json:"value"`
	Currency string `json:"currency"`
}

type operationObject struct {
	ID        string            `json:"id"`
	PaymentID string            `json:"payment_id"`
	Amount    amount            `json:"amount"`
	Metadata  map[string]string `json:"metadata"`
	Status    string            `json:"status"`
	Test      bool              `json:"test"`
	Paid      *bool             `json:"paid"`
	Recipient struct {
		Account string `json:"account_id"`
	} `json:"recipient"`
	Confirmation struct {
		Type string `json:"type"`
		URL  string `json:"confirmation_url"`
	} `json:"confirmation"`
}

func (o Operation) metadata() map[string]string {
	return map[string]string{"order_id": o.OrderID, "operation_id": o.Key, "quote_version": strconv.FormatUint(o.Version, 10)}
}

func (o Operation) value() string {
	return fmt.Sprintf("%d.%02d", o.Amount/100, o.Amount%100)
}

func (o Operation) valid() bool {
	return keyPattern.MatchString(o.Key) && idPattern.MatchString(o.OrderID) && o.Amount > 0 && o.Amount <= 1<<53-1 &&
		o.Version > 0 && o.Version <= 1<<53-1 && (o.PaymentID == "" || idPattern.MatchString(o.PaymentID)) &&
		(o.ProviderID == "" || idPattern.MatchString(o.ProviderID))
}

func (y *yookassa) Sync(ctx context.Context, o Operation) (Result, error) {
	if !o.valid() {
		return Result{}, errors.New("неверные параметры операции")
	}
	if o.ProviderID == "" {
		result, err := y.request(ctx, o)
		if err != nil || result.Status == "pending" {
			return result, err
		}
		// Сначала фиксируем ID в MySQL. Окончательное решение принимаем
		// только после отдельного GET, в том числе при перезапуске.
		return Result{ID: result.ID, Status: "checking"}, nil
	}
	return y.request(ctx, o)
}

func (y *yookassa) request(ctx context.Context, o Operation) (Result, error) {
	endpoint := "https://api.yookassa.ru/v3/payments"
	if o.PaymentID != "" {
		endpoint = "https://api.yookassa.ru/v3/refunds"
	}
	method := http.MethodGet
	var body io.Reader
	if o.ProviderID == "" {
		method = http.MethodPost
		data := map[string]any{"amount": amount{o.value(), "RUB"}, "metadata": o.metadata()}
		if o.PaymentID != "" {
			data["payment_id"] = o.PaymentID
		} else {
			data["capture"] = true
			data["confirmation"] = map[string]string{"type": "redirect", "return_url": y.returnURL}
		}
		buf, err := json.Marshal(data)
		if err != nil {
			return Result{}, errUnverified
		}
		body = bytes.NewReader(buf)
	} else {
		endpoint += "/" + o.ProviderID
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return Result{}, errUnverified
	}
	req.SetBasicAuth(y.shop, y.secret)
	if method == http.MethodPost {
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotence-Key", o.Key)
	}
	resp, err := y.client.Do(req)
	if err != nil {
		return Result{}, errUnverified
	}
	defer resp.Body.Close()
	const limit = 64 << 10
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(b) > limit {
		return Result{}, errUnverified
	}
	if resp.StatusCode != http.StatusOK {
		if method == http.MethodPost && o.PaymentID == "" && creationRejected(resp.StatusCode, b) {
			return Result{}, ErrCreationRejected
		}
		return Result{}, errUnverified
	}
	var obj operationObject
	if json.Unmarshal(b, &obj) != nil {
		return Result{}, errUnverified
	}
	return y.verify(o, obj)
}

func creationRejected(status int, body []byte) bool {
	var problem struct {
		Type string `json:"type"`
		Code string `json:"code"`
	}
	if json.Unmarshal(body, &problem) != nil || problem.Type != "error" {
		return false
	}
	return status == http.StatusBadRequest && problem.Code == "invalid_request" ||
		status == http.StatusUnauthorized && problem.Code == "invalid_credentials" ||
		status == http.StatusForbidden && problem.Code == "forbidden"
}

func (y *yookassa) verify(o Operation, obj operationObject) (Result, error) {
	if !idPattern.MatchString(obj.ID) || o.ProviderID != "" && obj.ID != o.ProviderID ||
		obj.PaymentID != o.PaymentID || !maps.Equal(obj.Metadata, o.metadata()) ||
		obj.Amount.Currency != "RUB" || !equalDecimal(obj.Amount.Value, o.value()) {
		return Result{}, errUnverified
	}
	switch obj.Status {
	case "pending", "succeeded", "canceled":
	default:
		return Result{}, errUnverified
	}
	result := Result{ID: obj.ID, Status: obj.Status}
	// Для Refund ЮKassa возвращает payment_id и metadata, без test и paid.
	if o.PaymentID != "" {
		return result, nil
	}
	if !obj.Test || obj.Recipient.Account != y.shop || obj.Paid == nil || *obj.Paid != (obj.Status == "succeeded") {
		return Result{}, errUnverified
	}
	if obj.Status == "pending" && obj.Confirmation.URL != "" {
		u, err := url.Parse(obj.Confirmation.URL)
		if err != nil || obj.Confirmation.Type != "redirect" || u.Scheme != "https" || u.Host != "yoomoney.ru" || u.User != nil ||
			(u.Path != "/checkout/payments/v2/contract" && u.Path != "/api-pages/v2/payment-confirm/epl" && u.Path != "/payments/internal/confirmation" && u.Path != "/payments/external/confirmation") ||
			len(u.Query()["orderId"]) != 1 || u.Query().Get("orderId") != obj.ID {
			return Result{}, errUnverified
		}
		result.URL = obj.Confirmation.URL
	}
	return result, nil
}

// ЮKassa может вернуть целое число рублей без дробной части.
func equalDecimal(value, expected string) bool {
	return value == expected || strings.HasSuffix(expected, "0") && value == strings.TrimSuffix(expected, "0") ||
		strings.HasSuffix(expected, ".00") && value == strings.TrimSuffix(expected, ".00")
}
