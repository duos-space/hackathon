package main

import (
	"context"
	"database/sql"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/go-sql-driver/mysql"
)

func testDatabase(t *testing.T) (*sql.DB, *atomic.Bool) {
	t.Helper()
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	var offline atomic.Bool
	cfg.MySQL.DialFunc = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if offline.Load() {
			return nil, errors.New("нет соединения")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	db, err := openDB(cfg.MySQL)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, &offline
}

// Только для изолированной MySQL. Тест не изменяет схему и данные.
func TestMySQLHealth(t *testing.T) {
	phase := os.Getenv("TEST_MYSQL_SCHEMA")
	switch phase {
	case "":
		t.Skip("нужна изолированная MySQL")
	case "absent", "ready":
	default:
		t.Fatal("TEST_MYSQL_SCHEMA должен быть absent или ready")
	}
	db, offline := testDatabase(t)
	var zone, user string
	if err := db.QueryRowContext(t.Context(), "SELECT @@session.time_zone, SUBSTRING_INDEX(CURRENT_USER(), '@', 1)").Scan(&zone, &user); err != nil {
		t.Fatal("нет подключения к тестовой MySQL")
	}
	if zone != "+00:00" || user != os.Getenv("DB_USER") {
		t.Fatal("проверьте часовой пояс и пользователя MySQL")
	}

	versions := &testCatalog{current: "demo-v1"}
	h := routes(db, nil)
	check := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
		if w.Code != want || w.Header().Get("Set-Cookie") != "" {
			t.Fatalf("GET /health = %d, ожидался %d без cookie", w.Code, want)
		}
	}
	count := func() (int, error) {
		var n int
		err := db.QueryRowContext(t.Context(), "SELECT COUNT(*) FROM adventures").Scan(&n)
		return n, err
	}
	check(503)
	h = routes(db, versions)
	before, err := count()
	if phase == "absent" {
		var sqlErr *mysql.MySQLError
		if !errors.As(err, &sqlErr) || sqlErr.Number != 1146 {
			t.Fatal("ожидалась пустая БД без таблицы adventures")
		}
		check(503)
		return
	}
	if err != nil {
		t.Fatal("таблица adventures недоступна")
	}
	check(200)
	versions.current = ""
	check(503)
	versions.current = "demo-v1"
	check(200)
	db.SetMaxIdleConns(0)
	offline.Store(true)
	check(503)
	offline.Store(false)
	check(200)
	if after, err := count(); err != nil || after != before {
		t.Fatal("число сессий должно остаться прежним")
	}
}
