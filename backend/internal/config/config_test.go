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
