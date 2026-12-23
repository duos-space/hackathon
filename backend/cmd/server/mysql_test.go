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
	"os/exec"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/go-sql-driver/mysql"
)

// Только для изолированной MySQL. Тест не изменяет схему и данные.
func TestMySQLHealth(t *testing.T) {
	phase := os.Getenv("TEST_MYSQL_SCHEMA")
	switch phase {
	case "":
		t.Skip("нужна изолированная MySQL")
	case "absent", "missing-order-table", "missing-key", "required-column", "read-only", "schema-read-only", "generated-column", "ready":
	default:
		t.Fatal("TEST_MYSQL_SCHEMA должен быть absent, missing-order-table, missing-key, required-column, read-only, schema-read-only, generated-column или ready")
	}
	db, offline := testDatabase(t)
	var zone, user string
	if err := db.QueryRowContext(t.Context(), "SELECT @@session.time_zone, SUBSTRING_INDEX(CURRENT_USER(), '@', 1)").Scan(&zone, &user); err != nil {
		t.Fatal("нет подключения к тестовой MySQL")
	}
	if zone != "+00:00" || user != os.Getenv("DB_USER") {
		t.Fatal("проверьте часовой пояс и пользователя MySQL")
	}

	versions := testVersions(t, "demo-v1")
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
	defer func() {
		if after, err := count(); err != nil || after != before {
			t.Error("число сессий должно остаться прежним")
		}
	}()
	if phase == "missing-order-table" {
		var present int
		err := db.QueryRowContext(t.Context(), `SELECT COUNT(*) FROM information_schema.tables
 WHERE table_schema=DATABASE() AND table_name IN ('checkout_holds','notification_deliveries')`).Scan(&present)
		if err != nil || present != 1 {
			t.Fatal("ожидалось отсутствие одной из таблиц резервов или уведомлений")
		}
		check(503)
		return
	}
	if phase == "read-only" {
		var readOnly bool
		if err := db.QueryRowContext(t.Context(), "SELECT @@GLOBAL.read_only").Scan(&readOnly); err != nil || !readOnly {
			t.Fatal("ожидался режим read_only")
		}
		check(503)
		return
	}
	if phase == "schema-read-only" {
		var options string
		var otherReadOnly bool
		err := db.QueryRowContext(t.Context(), `SELECT options,
            @@GLOBAL.read_only OR @@GLOBAL.innodb_read_only OR @@SESSION.transaction_read_only
            FROM information_schema.schemata_extensions WHERE schema_name = DATABASE()`).Scan(&options, &otherReadOnly)
		if err != nil || otherReadOnly || !strings.Contains(options, "READ ONLY=1") {
			t.Fatal("ожидался запрет записи только для текущей базы")
		}
		check(503)
		return
	}
	if phase == "generated-column" {
		var generated bool
		err := db.QueryRowContext(t.Context(), `SELECT generation_expression <> ''
            FROM information_schema.columns WHERE table_schema = DATABASE()
            AND table_name = 'adventures' AND column_name = 'catalog_version'`).Scan(&generated)
		if err != nil || !generated {
			t.Fatal("ожидался вычисляемый catalog_version")
		}
		check(503)
		return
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
	h = routes(db, nil)
	check(503)
	h = routes(db, versions)
	check(200)
	db.SetMaxIdleConns(0)
	offline.Store(true)
	check(503)
	offline.Store(false)
	check(200)
}

// Драйвер создает собственный логгер при инициализации пакета. Отдельный
// процесс позволяет проверить его stderr вместе с журналом приложения.
func TestMySQLTCPReset(t *testing.T) {
	if os.Getenv("TEST_MYSQL_TCP_RESET") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestMySQLTCPReset$")
		cmd.Env = []string{"TEST_MYSQL_TCP_RESET=1"}
		output, err := cmd.CombinedOutput()
		if err != nil || !bytes.Contains(output, []byte("сбой подключения к MySQL")) {
			t.Fatal("ожидалась безопасная диагностика обрыва соединения")
		}
		for _, detail := range []string{"127.0.0.1", "[mysql]", "reset-test-password", "@tcp("} {
			if bytes.Contains(output, []byte(detail)) {
				t.Fatal("в журнал попали детали подключения")
			}
		}
		return
	}

	ln, err := net.ListenTCP("tcp4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	done := make(chan error, 1)
	go func() {
		conn, err := ln.AcceptTCP()
		if err == nil {
			err = conn.SetLinger(0)
			conn.Close()
		}
		done <- err
	}()
	t.Setenv("PORT", "8080")
	t.Setenv("DB_HOST", "127.0.0.1")
	t.Setenv("DB_PORT", strconv.Itoa(ln.Addr().(*net.TCPAddr).Port))
	t.Setenv("DB_USER", "app")
	t.Setenv("DB_PASSWORD", "reset-test-password")
	t.Setenv("DB_NAME", "adventures")
	t.Setenv("DB_TLS", "false")
	cfg, err := config.Load()
	if err != nil {
		t.Fatal(err)
	}
	db, err := openDB(cfg.MySQL)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	w := httptest.NewRecorder()
	routes(db, testVersions(t, "demo-v1")).ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/health", nil))
	ln.Close()
	if err := <-done; err != nil || w.Code != 503 || strings.Contains(w.Body.String(), "127.0.0.1") {
		t.Fatal("ожидался обрыв TCP и ответ 503 без адреса")
	}
}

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
