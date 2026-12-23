package config

import (
	"strings"
	"testing"
	"time"
)

func setEnv(t *testing.T) {
	t.Setenv("PORT", "8080")
	t.Setenv("DB_HOST", "::1")
	t.Setenv("DB_PORT", "3307")
	t.Setenv("DB_USER", "app")
	t.Setenv("DB_PASSWORD", "test-only@/?")
	t.Setenv("DB_NAME", "adventure")
	t.Setenv("DB_TLS", "true")
}

func TestLoad(t *testing.T) {
	setEnv(t)
	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	db := cfg.MySQL
	if cfg.Port != "8080" || db.Addr != "[::1]:3307" || db.User != "app" ||
		db.Passwd != "test-only@/?" || db.DBName != "adventure" {
		t.Fatal("неверные параметры подключения")
	}
	if !db.ParseTime || db.Loc != time.UTC || db.Params["time_zone"] != "'+00:00'" {
		t.Fatal("соединение должно использовать UTC")
	}
	if db.TLS == nil || db.TLS.InsecureSkipVerify || db.TLS.ServerName != "::1" || db.AllowFallbackToPlaintext {
		t.Fatal("требуется проверка сертификата MySQL")
	}
	t.Setenv("DB_TLS", "false")
	t.Setenv("PORT", "65535")
	t.Setenv("DB_PORT", "1")
	cfg, err = Load()
	if err != nil || cfg.MySQL.TLS != nil {
		t.Fatal("локальное подключение без TLS на допустимых портах")
	}
}

func TestInvalidConfig(t *testing.T) {
	for _, tc := range []struct{ key, value string }{
		{"PORT", "0"}, {"PORT", "65536"}, {"DB_PORT", "-1"}, {"DB_PORT", "abc"},
		{"DB_HOST", "app:test-only@tcp(db:3306)/adventure"}, {"DB_HOST", ""},
		{"DB_HOST", "db..internal"}, {"DB_HOST", ".internal"}, {"DB_HOST", "db.."},
		{"DB_HOST", "-db"}, {"DB_HOST", "db-"}, {"DB_HOST", "db:3306"},
		{"DB_HOST", "db_host"}, {"DB_HOST", "999.0.0.1"},
		{"DB_HOST", strings.Repeat("x", 64)}, {"DB_HOST", strings.Repeat("a.", 126) + "db"},
		{"DB_USER", "root"}, {"DB_USER", ""}, {"DB_PASSWORD", ""}, {"DB_NAME", " "},
		{"DB_TLS", "skip-verify"}, {"DB_TLS", ""},
	} {
		t.Run(tc.key, func(t *testing.T) {
			setEnv(t)
			t.Setenv(tc.key, tc.value)
			_, err := Load()
			if err == nil || !strings.Contains(err.Error(), tc.key) || strings.Contains(err.Error(), "test-only") {
				t.Fatal("ожидается безопасная ошибка с именем переменной")
			}
		})
	}
}

func TestValidHosts(t *testing.T) {
	setEnv(t)
	for _, host := range []string{"db", "localhost", "db-1.Internal.", "127.0.0.1", "2001:db8::1",
		strings.Repeat("x", 63), strings.Repeat("a.", 126) + "b."} {
		t.Setenv("DB_HOST", host)
		cfg, err := Load()
		if err != nil || cfg.MySQL.TLS.ServerName != host {
			t.Errorf("допустимый хост отклонен или изменен: %s", host)
		}
	}
}
