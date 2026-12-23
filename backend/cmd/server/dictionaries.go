package main

import "github.com/duos-space/hackathon/backend/internal/model"

// Справочники формы из контракта #6 до подключения версий каталога в #12.
// Наличие справочников не означает готовность маршрутов для /health.
func demoDictionaries() model.Dictionaries {
	return model.Dictionaries{
		CatalogVersion: "demo-v1",
		Cities: []model.Choice{
			{ID: "vladimir", Label: "Владимир"},
			{ID: "kaluga", Label: "Калуга"},
			{ID: "moscow", Label: "Москва"},
			{ID: "tula", Label: "Тула"},
			{ID: "yaroslavl", Label: "Ярославль"},
		},
		OriginCityIDs: []string{"moscow"},
		Transports:    []model.Choice{{ID: "train", Label: "Поезд"}},
		Moods: []model.Choice{
			{ID: "discovery", Label: "Открытия"},
			{ID: "calm", Label: "Спокойствие"},
			{ID: "festive", Label: "Праздник"},
		},
	}
}
