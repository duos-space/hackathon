package main

import "github.com/duos-space/hackathon/backend/internal/model"

type testCatalog struct {
	current  string
	versions map[string]model.Dictionaries
}

func (c *testCatalog) Ready() bool               { return c.current != "" }
func (c *testCatalog) CurrentVersion() string    { return c.current }
func (c *testCatalog) HasVersion(id string) bool { _, ok := c.versions[id]; return ok }

func (c *testCatalog) Dictionaries(id string) (model.Dictionaries, error) {
	if dict, ok := c.versions[id]; ok {
		return dict, nil
	}
	return model.Dictionaries{}, model.ErrInvalidState
}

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
