package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog/testdata"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/service"
)

func TestMySQLAvailability(t *testing.T) {
	if os.Getenv("TEST_MYSQL_SCHEMA") != "ready" {
		t.Skip("нужна изолированная MySQL с таблицей adventures")
	}
	db, _ := testDatabase(t)
	versions := testVersions(t, "demo-v1")
	const url = "https://demo.test/api/v1/adventure"
	const header = "X-Adventure-Generation"
	first := httptest.NewRecorder()
	routes(db, versions).ServeHTTP(first, httptest.NewRequest("GET", url, nil))
	cookie := replacementCookie(t, first)
	key := sha256.Sum256([]byte(cookie.Value))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DELETE FROM adventures WHERE session_hash = ?", key[:]); err != nil {
			t.Error("не удалось удалить тестовую сессию")
		}
	})

	d, _ := testdata.Fixture(t)
	for revision, want := range []int{2, 0} {
		h := routesWithInventory(db, versions, func(ctx context.Context, route string) ([]inventory.Option, error) {
			if want == 0 || route == "rail-east" {
				return nil, nil
			}
			return inventory.Demo(ctx, route)
		})
		body, err := json.Marshal(struct {
			Revision int `json:"revision"`
			model.Search
		}{revision, d.Demo})
		if err != nil {
			t.Fatal(err)
		}
		r := httptest.NewRequest("PUT", url+"/search", bytes.NewReader(body))
		r.AddCookie(cookie)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Origin", "https://demo.test")
		r.Header.Set(header, first.Header().Get(header))
		result := httptest.NewRecorder()
		h.ServeHTTP(result, r)
		var view service.View
		if result.Code != 200 || json.Unmarshal(result.Body.Bytes(), &view) != nil || view.Stage != "offers" ||
			view.Revision != uint64(revision+1) || view.Offers == nil || len(view.Offers) != want {
			t.Fatalf("поиск при %d доступных направлениях: HTTP %d, конвертов %d", want, result.Code, len(view.Offers))
		}
		// После перезапуска доступны все три поездки. GET должен сохранить прежний выбор.
		get := httptest.NewRequest("GET", url, nil)
		get.AddCookie(cookie)
		after := httptest.NewRecorder()
		routes(db, versions).ServeHTTP(after, get)
		if after.Code != 200 || !bytes.Equal(after.Body.Bytes(), result.Body.Bytes()) || after.Header().Get(header) != first.Header().Get(header) {
			t.Fatalf("при восстановлении %d конвертов изменился результат поиска, HTTP %d", want, after.Code)
		}
	}
}
