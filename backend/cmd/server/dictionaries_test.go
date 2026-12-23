package main

import (
	"testing"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
)

// Первый ID задает текущую версию. Последующие доступны сохраненным сессиям.
func testVersions(t *testing.T, versions ...string) *catalog.Catalog {
	t.Helper()
	d, public := testdata.Fixture(t)
	d.Dictionaries.CatalogVersion = versions[0]
	files := testdata.Files(t, d)
	for _, id := range versions[1:] {
		d.Dictionaries.CatalogVersion = id
		files[id+".json"] = testdata.Files(t, d)[id+".json"]
	}
	c, err := catalog.Load(files, public)
	if err != nil {
		t.Fatal(err)
	}
	return c
}
