// Package pricing рассчитывает стоимость группы в целых копейках.
package pricing

import (
	"cmp"
	"errors"
	"maps"
	"math"
	"math/bits"
	"slices"
	"strings"
	"unicode/utf8"
)

// Верхняя граница Money в контракте MVP.
const maxMoney = 1<<53 - 1

var ErrInvalidQuote = errors.New("некорректный расчет стоимости заказа")

type Quote struct {
	Version      uint64       `json:"version"`
	Currency     string       `json:"currency"`
	TotalKopecks int64        `json:"totalKopecks"`
	Lines        []Line       `json:"lines"`
	Adjustments  []Adjustment `json:"adjustments"`
}

type Line struct {
	ServiceID    string `json:"serviceId"`
	BaseKopecks  int64  `json:"baseKopecks"`
	TotalKopecks int64  `json:"totalKopecks"`
}

type Adjustment struct {
	ID            string  `json:"id"`
	Kind          string  `json:"kind"`
	Recipient     string  `json:"recipient"`
	ServiceID     string  `json:"serviceId,omitempty"`
	Included      bool    `json:"included"`
	AmountKopecks int64   `json:"amountKopecks"`
	Shares        []Share `json:"shares"`
}

type Share struct {
	ServiceID     string `json:"serviceId"`
	AmountKopecks int64  `json:"amountKopecks"`
}

// Calculate принимает один базовый тариф на услугу. Входные доли не используются.
// Сначала учитываются сборы, затем индивидуальные скидки, последними - общие.
func Calculate(bases map[string]int64, adjustments []Adjustment) (Quote, error) {
	return CalculateVersion(1, bases, adjustments)
}

// CalculateVersion отделяет версию условий заказа от правил расчета сумм.
func CalculateVersion(version uint64, bases map[string]int64, adjustments []Adjustment) (Quote, error) {
	if version == 0 || version > 1<<53-1 || len(bases) == 0 {
		return Quote{}, ErrInvalidQuote
	}
	q := Quote{Version: version, Currency: "RUB", Adjustments: append([]Adjustment{}, adjustments...)}
	index := make(map[string]int, len(bases))
	for _, id := range slices.Sorted(maps.Keys(bases)) {
		base := bases[id]
		if strings.TrimSpace(id) == "" || base < 0 || base > maxMoney || base > math.MaxInt64-q.TotalKopecks {
			return Quote{}, ErrInvalidQuote
		}
		index[id] = len(q.Lines)
		q.Lines = append(q.Lines, Line{ServiceID: id, BaseKopecks: base, TotalKopecks: base})
		q.TotalKopecks += base
	}

	slices.SortFunc(q.Adjustments, func(a, b Adjustment) int {
		return cmp.Or(cmp.Compare(a.phase(), b.phase()), cmp.Compare(a.ID, b.ID))
	})
	seen := make(map[string]bool, len(adjustments))
	for i := range q.Adjustments {
		a := &q.Adjustments[i]
		a.Shares = []Share{}
		amount := a.AmountKopecks
		idx, exists := index[a.ServiceID]
		if strings.TrimSpace(a.ID) == "" || strings.TrimSpace(a.ID) != a.ID || utf8.RuneCountInString(a.ID) > 64 || seen[a.ID] ||
			strings.TrimSpace(a.Recipient) == "" || utf8.RuneCountInString(a.Recipient) > 128 ||
			(a.ServiceID != "" && !exists) || amount < 0 || amount > maxMoney {
			return Quote{}, ErrInvalidQuote
		}
		seen[a.ID] = true
		switch a.Kind {
		case "tax", "fee", "supplier_fee", "service_fee":
			if a.Included {
				continue
			}
			if amount > math.MaxInt64-q.TotalKopecks {
				return Quote{}, ErrInvalidQuote
			}
		case "discount":
			if a.Included || amount > q.TotalKopecks {
				return Quote{}, ErrInvalidQuote
			}
			amount = -amount
		default:
			return Quote{}, ErrInvalidQuote
		}
		q.TotalKopecks += amount
		if exists {
			q.Lines[idx].TotalKopecks += amount
			if q.Lines[idx].TotalKopecks < 0 {
				return Quote{}, ErrInvalidQuote
			}
		} else if !a.distribute(q.Lines) {
			return Quote{}, ErrInvalidQuote
		}
	}

	unassigned := q.TotalKopecks
	for _, line := range q.Lines {
		unassigned -= line.TotalKopecks
	}
	// Полная скидка на отдельную услугу допустима, на весь заказ - нет.
	if unassigned != 0 || q.TotalKopecks < 1 || q.TotalKopecks > maxMoney {
		return Quote{}, ErrInvalidQuote
	}
	return q, nil
}

func (a Adjustment) phase() int {
	if a.Kind != "discount" {
		return 0
	}
	if a.ServiceID != "" {
		return 1
	}
	return 2
}

// В каждом неполном раунде скидки исчерпывается остаток хотя бы одной услуги.
// Доли одной и той же услуги за разные раунды входят в одну строку.
func (a *Adjustment) distribute(lines []Line) bool {
	discount := a.Kind == "discount"
	for _, l := range lines {
		a.Shares = append(a.Shares, Share{ServiceID: l.ServiceID})
	}
	left := a.AmountKopecks
	for left > 0 {
		round := split(lines, left, discount)
		if len(round) == 0 {
			return false
		}
		for _, part := range round {
			l := &lines[part.index]
			value := part.value
			if discount {
				value = min(value, l.TotalKopecks)
				l.TotalKopecks -= value
			} else {
				l.TotalKopecks += value
			}
			a.Shares[part.index].AmountKopecks += value
			left -= value
		}
	}
	for _, share := range a.Shares {
		left += share.AmountKopecks
	}
	return left == a.AmountKopecks
}

type portion struct {
	index     int
	value     int64
	remainder uint64
}

func split(lines []Line, amount int64, discount bool) []portion {
	parts := make([]portion, 0, len(lines))
	var sum uint64
	for i, line := range lines {
		if discount && line.TotalKopecks == 0 {
			continue
		}
		parts = append(parts, portion{index: i})
		sum += uint64(line.BaseKopecks)
	}
	if len(parts) == 0 {
		return nil
	}
	left := amount
	for i, p := range parts {
		weight, denominator := uint64(lines[p.index].BaseKopecks), sum
		if sum == 0 {
			weight, denominator = 1, uint64(len(parts))
		}
		// Произведение может не поместиться в 64 бита. Частное не больше amount.
		hi, lo := bits.Mul64(uint64(amount), weight)
		value, rem := bits.Div64(hi, lo, denominator)
		parts[i].value, parts[i].remainder = int64(value), rem
		left -= int64(value)
	}
	// При равенстве остатков сохраняется исходный порядок по ID услуги.
	slices.SortStableFunc(parts, func(a, b portion) int { return cmp.Compare(b.remainder, a.remainder) })
	for i := range left {
		parts[i].value++
	}
	return parts
}
