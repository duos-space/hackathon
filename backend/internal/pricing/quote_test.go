package pricing

import (
	"fmt"
	"math"
	"reflect"
	"slices"
	"testing"
)

func charge(id, kind, service string, amount int64) Adjustment {
	return Adjustment{ID: id, Kind: kind, ServiceID: service, AmountKopecks: amount, Recipient: "Демо"}
}

func TestQuoteGroup(t *testing.T) {
	bases := map[string]int64{"s1": 240000, "s2": 240000, "s3": 120000, "s4": 299000}
	tax := charge("tax1", "tax", "s4", 9000)
	tax.Included = true
	fee := charge("fee1", "service_fee", "", 1000)
	input := []Adjustment{tax, fee}
	q, err := Calculate(bases, input)
	if err != nil {
		t.Fatal(err)
	}
	if q.Currency != "RUB" || q.Version != 1 || q.TotalKopecks != 900000 || !slices.Equal(q.Lines, []Line{
		{"s1", 240000, 240267}, {"s2", 240000, 240267}, {"s3", 120000, 120133}, {"s4", 299000, 299333},
	}) {
		t.Fatalf("расчет группы: %+v", q)
	}
	fee.Shares = []Share{{"s1", 267}, {"s2", 267}, {"s3", 133}, {"s4", 333}}
	tax.Shares = []Share{}
	if !reflect.DeepEqual(q.Adjustments, []Adjustment{fee, tax}) {
		t.Fatalf("начисления: %+v", q.Adjustments)
	}
	if input[0].ID != "tax1" || input[1].Shares != nil {
		t.Fatal("изменились исходные начисления")
	}
	input[0].ID = "другой"
	bases["s1"] = 0
	if q.Adjustments[1].ID != "tax1" || q.Lines[0].BaseKopecks != 240000 {
		t.Fatal("предыдущая версия зависит от входных данных")
	}
}

func TestAllocateIndependently(t *testing.T) {
	q, err := Calculate(map[string]int64{"c": 0, "a": 0, "b": 0}, []Adjustment{
		charge("1", "supplier_fee", "", 2),
		charge("2", "service_fee", "", 1),
		charge("3", "fee", "c", 10),
		charge("4", "discount", "", 2),
	})
	if err != nil {
		t.Fatal(err)
	}
	if q.TotalKopecks != 11 || !slices.Equal(q.Lines, []Line{{"a", 0, 1}, {"b", 0, 0}, {"c", 0, 10}}) {
		t.Fatalf("при нулевой базе: %+v", q)
	}
	for i, want := range [][]Share{
		{{"a", 1}, {"b", 1}, {"c", 0}},
		{{"a", 1}, {"b", 0}, {"c", 0}},
		{},
		{{"a", 1}, {"b", 1}, {"c", 0}},
	} {
		if !slices.Equal(q.Adjustments[i].Shares, want) {
			t.Errorf("начисление %d: %+v", i, q.Adjustments[i])
		}
	}
}

func TestDiscountRounds(t *testing.T) {
	// Перед общей скидкой остатки 1, 27, 35, 100. Каждый новый раунд
	// исключает еще одну услугу. Вторая скидка остается последней услуге.
	bases := map[string]int64{"d": 100, "c": 100, "b": 100, "a": 100}
	adjustments := []Adjustment{
		charge("2", "discount", "", 10),
		charge("a", "discount", "a", 99),
		charge("b", "discount", "b", 73),
		charge("c", "discount", "c", 65),
		charge("1", "discount", "", 100),
	}
	q, err := Calculate(bases, adjustments)
	if err != nil {
		t.Fatal(err)
	}
	if q.TotalKopecks != 53 || !slices.Equal(q.Lines, []Line{
		{"a", 100, 0}, {"b", 100, 0}, {"c", 100, 0}, {"d", 100, 53},
	}) || !slices.Equal(q.Adjustments[3].Shares, []Share{{"a", 1}, {"b", 27}, {"c", 35}, {"d", 37}}) ||
		!slices.Equal(q.Adjustments[4].Shares, []Share{{"a", 0}, {"b", 0}, {"c", 0}, {"d", 10}}) {
		t.Fatalf("распределение скидок: %+v", q)
	}
	slices.Reverse(adjustments)
	again, err := Calculate(bases, adjustments)
	if err != nil || !reflect.DeepEqual(q, again) {
		t.Fatalf("результат зависит от порядка входных данных: %+v, %v", again, err)
	}
}

func TestBounds(t *testing.T) {
	// Произведение суммы и веса выходит за пределы 64 бит.
	q, err := Calculate(map[string]int64{"a": maxMoney - 3, "b": 3}, []Adjustment{
		charge("x", "discount", "", maxMoney-1),
	})
	if err != nil || q.TotalKopecks != 1 || !slices.Equal(q.Adjustments[0].Shares, []Share{{"a", maxMoney - 4}, {"b", 3}}) {
		t.Fatalf("большие суммы: %+v, %v", q, err)
	}
	q, err = Calculate(map[string]int64{"a": maxMoney}, nil)
	if err != nil || q.TotalKopecks != maxMoney || q.Adjustments == nil {
		t.Fatalf("верхняя граница: %+v, %v", q, err)
	}
	q, err = Calculate(map[string]int64{"a": 1}, []Adjustment{
		charge("x", "discount", "a", 3), charge("y", "supplier_fee", "a", 2), charge("z", "discount", "", 0),
	})
	if err == nil || !reflect.DeepEqual(q, Quote{}) {
		t.Fatalf("принят нулевой итог: %+v, %v", q, err)
	}
}

// TC-11.3. Нулевая услуга допустима, если по заказу остается хотя бы копейка.
func TestMinimumQuote(t *testing.T) {
	bases := map[string]int64{"a": 10, "b": 10}
	adjustments := []Adjustment{charge("individual", "discount", "a", 10), charge("all", "discount", "", 10)}
	for _, version := range []uint64{1, 2} {
		adjustments[1].AmountKopecks = 10
		if q, err := CalculateVersion(version, bases, adjustments); err == nil || !reflect.DeepEqual(q, Quote{}) {
			t.Fatalf("полная скидка принята для версии %d", version)
		}
		adjustments[1].AmountKopecks--
		q, err := CalculateVersion(version, bases, adjustments)
		if err != nil || q.TotalKopecks != 1 || !slices.Equal(q.Lines, []Line{{"a", 10, 0}, {"b", 10, 1}}) {
			t.Fatalf("отклонен допустимый расчет: %+v, %v", q, err)
		}
	}
}

func TestInvalidQuote(t *testing.T) {
	bases := map[string]int64{"a": 10, "b": 100}
	included := charge("1", "discount", "", 10)
	included.Included = true
	missing := charge("1", "fee", "", 1)
	missing.Recipient = ""
	for name, adjustments := range map[string][]Adjustment{
		"individual": {charge("1", "fee", "a", 1), charge("2", "discount", "a", 12)},
		"group":      {charge("1", "discount", "a", 5), charge("2", "discount", "", 106)},
		"unknown":    {charge("1", "fee", "c", 0)},
		"duplicate":  {charge("1", "discount", "", 1), charge("1", "tax", "a", 1)},
		"empty":      {charge("", "tax", "a", 1)},
		"recipient":  {missing},
		"kind":       {charge("1", "refund", "", 1)},
		"included":   {included},
		"negative":   {charge("1", "fee", "", -1)},
		"overflow":   {charge("1", "tax", "", math.MaxInt64)},
		"total":      {charge("1", "fee", "", maxMoney)},
	} {
		t.Run(name, func(t *testing.T) {
			if q, err := Calculate(bases, adjustments); err != ErrInvalidQuote || !reflect.DeepEqual(q, Quote{}) {
				t.Fatalf("получен расчет %+v, ошибка %v", q, err)
			}
		})
	}
	overflow := map[string]int64{}
	for i := range 1025 {
		overflow[fmt.Sprint(i)] = maxMoney
	}
	for _, invalid := range []map[string]int64{nil, {"": 1}, {"a": -1}, {"a": maxMoney + 1}, overflow} {
		if _, err := Calculate(invalid, nil); err != ErrInvalidQuote {
			t.Fatalf("неверные базовые тарифы, ошибка %v", err)
		}
	}
}

func TestQuoteVersions(t *testing.T) {
	for _, version := range []uint64{0, 1, 2, 1<<53 - 1, 1 << 53} {
		q, err := CalculateVersion(version, map[string]int64{"hotel": 99}, nil)
		if version == 0 || version >= 1<<53 {
			if err != ErrInvalidQuote {
				t.Errorf("принята версия %d", version)
			}
		} else if err != nil || q.Version != version || q.TotalKopecks != 99 {
			t.Errorf("версия %d: %+v, %v", version, q, err)
		}
	}
}
