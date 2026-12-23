// Package inventory читает доступные комплекты без резервирования мест.
package inventory

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/duos-space/hackathon/backend/internal/pricing"
)

type Source func(context.Context, string) ([]Option, error)

type Option struct {
	Access       string               `json:"access"`
	RouteID      string               `json:"routeId"`
	City         string               `json:"city"`
	Version      uint64               `json:"version"`
	Demo         bool                 `json:"demo"`
	Adult        *int64               `json:"adultKopecks"`
	Child        *int64               `json:"childKopecks"`
	HoldSeconds  int                  `json:"holdSeconds"`
	Cancellation string               `json:"cancellationTerms"`
	Segments     []Leg                `json:"segments"`
	Nights       []Room               `json:"nights"`
	NightRates   []Rate               `json:"nightRates"`
	Adjustments  []pricing.Adjustment `json:"adjustments"`
}

type Leg struct {
	ID        string    `json:"segmentId"`
	Kind      string    `json:"kind"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Number    string    `json:"number"`
	Departure time.Time `json:"departure"`
	Arrival   time.Time `json:"arrival"`
	Adult     []string  `json:"adultSeats"`
	Child     []string  `json:"childSeats"`
}

type Room struct {
	Date        string `json:"date"`
	Available   bool   `json:"available"`
	MaxAdults   int    `json:"maxAdults"`
	MaxChildren int    `json:"maxChildren"`
}

type Rate struct {
	Adults   int    `json:"adults"`
	Children int    `json:"children"`
	Price    *int64 `json:"rateKopecks"`
}

var ErrUnavailable = errors.New("нет полного ответа поставщика")

// NewSource не переключает работающий стенд на локальные остатки при сетевой ошибке.
func NewSource(address, token string) (Source, error) {
	if address == "" && token == "" {
		return Demo, nil
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))) ||
		len(strings.TrimSpace(token)) < 32 {
		return nil, errors.New("проверьте SUPPLIER_URL и SUPPLIER_TOKEN")
	}
	client := http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, route string) ([]Option, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.JoinPath("v1/routes", url.PathEscape(route)).String(), nil)
		if err != nil {
			return nil, ErrUnavailable
		}
		req.Header.Set("Authorization", "Bearer "+token)
		resp, err := client.Do(req)
		if err != nil {
			return nil, ErrUnavailable
		}
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, nil
		}
		if resp.StatusCode != http.StatusOK {
			return nil, ErrUnavailable
		}
		const limit = 256 << 10
		raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(raw) > limit {
			return nil, ErrUnavailable
		}
		option, err := decodeOption(raw)
		if err != nil || option.RouteID != route || !option.Demo || option.Version == 0 ||
			option.Adult == nil || option.Child == nil || len(option.Segments) == 0 || len(option.NightRates) == 0 || option.HoldSeconds <= 0 || option.Cancellation == "" {
			return nil, ErrUnavailable
		}
		return []Option{option}, nil
	}, nil
}

// Нулевое начисление и сбор сверх тарифа должны быть указаны явно.
func decodeOption(raw []byte) (Option, error) {
	var data struct {
		Option
		Charges []struct {
			pricing.Adjustment
			Amount   *int64 `json:"amountKopecks"`
			Included *bool  `json:"included"`
		} `json:"adjustments"`
	}
	if json.Unmarshal(raw, &data) != nil {
		return Option{}, ErrUnavailable
	}
	for _, item := range data.Charges {
		if item.Amount == nil || item.Included == nil {
			return Option{}, ErrUnavailable
		}
		charge := item.Adjustment
		charge.AmountKopecks = *item.Amount
		charge.Included = *item.Included
		data.Option.Adjustments = append(data.Option.Adjustments, charge)
	}
	return data.Option, nil
}
