package main

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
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
	case "absent", "missing-key", "required-column", "ready":
	default:
		t.Fatal("TEST_MYSQL_SCHEMA должен быть absent, missing-key, required-column или ready")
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
	if phase == "required-column" {
		var required bool
		err := db.QueryRowContext(t.Context(), `SELECT is_nullable = 'NO' AND column_default IS NULL
            FROM information_schema.columns WHERE table_schema = DATABASE()
            AND table_name = 'adventures' AND column_name = 'legacy_id'`).Scan(&required)
		if err != nil || !required {
			t.Fatal("ожидался обязательный столбец legacy_id без значения по умолчанию")
		}
		check(503)
		return
	}
	if phase == "missing-key" {
		var keys int
		err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM information_schema.statistics
            WHERE table_schema = DATABASE() AND table_name = 'adventures' AND index_name = 'PRIMARY'`).Scan(&keys)
		if err != nil || keys != 0 {
			t.Fatal("ожидалась таблица adventures без первичного ключа")
		}
		check(503)
		return
	}
	check(200)
	t.Run("wrong password", func(t *testing.T) {
		cfg, err := config.Load()
		if err != nil {
			t.Fatal(err)
		}
		bad := cfg.MySQL.Clone()
		bad.Passwd += "-wrong"
		denied, err := openDB(bad)
		if err != nil {
			t.Fatal(err)
		}
		defer denied.Close()
		var logs bytes.Buffer
		original := log.Writer()
		log.SetOutput(&logs)
		defer log.SetOutput(original)
		w := httptest.NewRecorder()
		routes(denied, versions).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
		if w.Code != 503 || !strings.Contains(logs.String(), "1045") || strings.Contains(w.Body.String(), "1045") {
			t.Error("код отказа MySQL должен быть только в журнале сервера")
		}
		for _, value := range []string{bad.Passwd, bad.Addr, "@tcp(", "Access denied for user"} {
			if strings.Contains(logs.String()+w.Body.String(), value) {
				t.Error("обнаружены детали подключения")
			}
		}
	})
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
