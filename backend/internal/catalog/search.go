package catalog

import (
	"slices"
	"time"

	"github.com/duos-space/hackathon/backend/internal/model"
)

// ValidateSearch применяет одинаковые правила к демоанкете и вводу путешественника.
func (v *Version) ValidateSearch(s model.Search) map[string]string {
	d := v.data.Dictionaries
	fields := make(map[string]string)
	if !slices.Contains(d.OriginCityIDs, s.OriginCityID) {
		fields["originCityId"] = "Выберите доступный город отправления."
	}
	if !slices.ContainsFunc(d.Transports, func(c model.Choice) bool { return c.ID == s.Transport }) {
		fields["transport"] = "Выберите транспорт из списка."
	}
	if !slices.ContainsFunc(d.Moods, func(c model.Choice) bool { return c.ID == s.Mood }) {
		fields["mood"] = "Выберите настроение из списка."
	}
	cities := ids{}
	for _, city := range d.Cities {
		cities[city.ID] = true
	}
	if !subset(s.ExcludedCityIDs, cities) {
		fields["excludedCityIds"] = "Выберите города из списка без повторов."
	}
	if !subset(s.VisitedCityIDs, cities) {
		fields["visitedCityIds"] = "Выберите города из списка без повторов."
	}

	start, fromErr := time.Parse(time.DateOnly, s.DateFrom)
	end, toErr := time.Parse(time.DateOnly, s.DateTo)
	if fromErr != nil {
		fields["dateFrom"] = "Укажите дату начала в формате ГГГГ-ММ-ДД."
	}
	if toErr != nil {
		fields["dateTo"] = "Укажите дату окончания в формате ГГГГ-ММ-ДД."
	}
	if s.DurationDays < 1 {
		fields["durationDays"] = "Укажите не менее одного дня."
	}
	if fromErr == nil && toErr == nil {
		if end.Before(start) {
			fields["dateTo"] = "Дата окончания не может быть раньше начала."
		} else if s.DurationDays > 0 && !fits(s.DateFrom, s.DateTo, s.DurationDays) {
			fields["durationDays"] = "Поездка должна помещаться в выбранные даты."
		}
	}
	if s.BudgetRub < 1 {
		fields["budgetRub"] = "Укажите положительный бюджет на всю группу."
	}
	if s.Adults < 1 {
		fields["adults"] = "Нужен хотя бы один взрослый."
	}
	if s.Children < 0 {
		fields["children"] = "Количество детей не может быть отрицательным."
	}
	if s.MaxTravelMinutes < 1 {
		fields["maxTravelMinutes"] = "Укажите положительное время в пути."
	}
	return fields
}
