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
	Minutes      int                  `json:"minutes"`
	NightRate    *int64               `json:"nightKopecks"`
	Tariff       string               `json:"tariff"`
	Scenario     string               `json:"scenario"`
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

func endpoint(address, token string) (*url.URL, error) {
	if address == "" && token == "" {
		return nil, nil
	}
	u, err := url.Parse(address)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Scheme != "https" && !(u.Scheme == "http" && (u.Hostname() == "127.0.0.1" || u.Hostname() == "localhost" || u.Hostname() == "::1"))) ||
		len(strings.TrimSpace(token)) < 32 {
		return nil, errors.New("проверьте SUPPLIER_URL и SUPPLIER_TOKEN")
	}
	return u, nil
}

func supplierClient() http.Client {
	return http.Client{Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
}

// NewSource не переключает работающий стенд на локальные остатки при сетевой ошибке.
func NewSource(address, token string) (Source, error) {
	u, err := endpoint(address, token)
	if err != nil {
		return nil, err
	}
	if u == nil {
		return Demo, nil
	}
	client := supplierClient()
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
		if err != nil || option.RouteID != route {
			return nil, ErrUnavailable
		}
		return []Option{option}, nil
	}, nil
}

// В контракте #53 нули и false отличаются от пропуска и null.
// После проверки преобразуем обязательные поля в обычные значения.
func decodeOption(raw []byte) (Option, error) {
	var data struct {
		Option
		Rooms []struct {
			Date        string `json:"date"`
			Available   *bool  `json:"available"`
			MaxAdults   *int   `json:"maxAdults"`
			MaxChildren *int   `json:"maxChildren"`
		} `json:"nights"`
		Rates []struct {
			Adults   *int   `json:"adults"`
			Children *int   `json:"children"`
			Price    *int64 `json:"rateKopecks"`
		} `json:"nightRates"`
		Charges []struct {
			pricing.Adjustment
			Amount   *int64 `json:"amountKopecks"`
			Included *bool  `json:"included"`
		} `json:"adjustments"`
	}
	if json.Unmarshal(raw, &data) != nil || !data.Demo || data.Version == 0 ||
		strings.TrimSpace(data.RouteID) == "" || strings.TrimSpace(data.City) == "" || strings.TrimSpace(data.Scenario) == "" ||
		strings.TrimSpace(data.Tariff) == "" || strings.TrimSpace(data.Cancellation) == "" || data.Minutes <= 0 || data.HoldSeconds <= 0 ||
		data.Adult == nil || *data.Adult < 0 || data.Child == nil || *data.Child < 0 || data.NightRate == nil || *data.NightRate < 0 ||
		len(data.Segments) == 0 || len(data.Rooms) == 0 || len(data.Rates) == 0 {
		return Option{}, ErrUnavailable
	}
	switch data.Access {
	case "early", "boarding", "immediate":
	default:
		return Option{}, ErrUnavailable
	}
	for _, leg := range data.Segments {
		// При исчерпании мест симулятор возвращает пустой массив для категории.
		if strings.TrimSpace(leg.ID) == "" || strings.TrimSpace(leg.Number) == "" || strings.TrimSpace(leg.From) == "" || strings.TrimSpace(leg.To) == "" ||
			leg.Departure.IsZero() || leg.Arrival.IsZero() || leg.Adult == nil || leg.Child == nil {
			return Option{}, ErrUnavailable
		}
		for _, seats := range [][]string{leg.Adult, leg.Child} {
			for _, seat := range seats {
				if strings.TrimSpace(seat) == "" {
					return Option{}, ErrUnavailable
				}
			}
		}
	}
	for _, r := range data.Rooms {
		if _, err := time.Parse(time.DateOnly, r.Date); err != nil || r.Available == nil || r.MaxAdults == nil || *r.MaxAdults < 0 || r.MaxChildren == nil || *r.MaxChildren < 0 {
			return Option{}, ErrUnavailable
		}
		data.Option.Nights = append(data.Option.Nights, Room{r.Date, *r.Available, *r.MaxAdults, *r.MaxChildren})
	}
	for _, r := range data.Rates {
		if r.Adults == nil || *r.Adults < 1 || r.Children == nil || *r.Children < 0 || r.Price == nil || *r.Price < 0 {
			return Option{}, ErrUnavailable
		}
		data.Option.NightRates = append(data.Option.NightRates, Rate{*r.Adults, *r.Children, r.Price})
	}
	for _, item := range data.Charges {
		if item.Amount == nil || *item.Amount < 0 || item.Included == nil || strings.TrimSpace(item.ID) == "" ||
			strings.TrimSpace(item.Recipient) == "" || strings.TrimSpace(item.Kind) == "" {
			return Option{}, ErrUnavailable
		}
		charge := item.Adjustment
		charge.AmountKopecks = *item.Amount
		charge.Included = *item.Included
		data.Option.Adjustments = append(data.Option.Adjustments, charge)
	}
	return data.Option, nil
}
