package payments

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"
)

// FindPayment восстанавливает только ID. Для принятия решения нужен GET платежа.
// Отсутствие в ограниченной выборке не доказывает отказ.
func (y *yookassa) FindPayment(ctx context.Context, op Operation, createdAt time.Time) (string, error) {
	if !op.valid() || op.PaymentID != "" || op.ProviderID != "" || createdAt.IsZero() {
		return "", errUnverified
	}
	q := url.Values{"limit": {"50"}, "created_at.gte": {createdAt.UTC().Add(-time.Minute).Format(time.RFC3339)}}
	for range 3 {
		page, err := y.paymentPage(ctx, q)
		if err != nil {
			return "", err
		}
		for _, item := range page.Items {
			if result, err := y.verify(op, item); err == nil {
				return result.ID, nil
			}
		}
		if page.Next == "" || len(page.Next) > 512 || page.Next == q.Get("cursor") {
			break
		}
		q.Set("cursor", page.Next)
	}
	return "", errUnverified
}

type paymentList struct {
	Type  string            `json:"type"`
	Items []operationObject `json:"items"`
	Next  string            `json:"next_cursor"`
}

func (y *yookassa) paymentPage(ctx context.Context, q url.Values) (paymentList, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.yookassa.ru/v3/payments?"+q.Encode(), nil)
	if err != nil {
		return paymentList{}, errUnverified
	}
	req.SetBasicAuth(y.shop, y.secret)
	resp, err := y.client.Do(req)
	if err != nil {
		return paymentList{}, errUnverified
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return paymentList{}, errUnverified
	}
	const limit = 1 << 20
	b, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	var page paymentList
	if err != nil || len(b) > limit || json.Unmarshal(b, &page) != nil || page.Type != "list" || len(page.Items) > 50 {
		return paymentList{}, errUnverified
	}
	return page, nil
}
