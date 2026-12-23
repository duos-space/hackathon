package config

import (
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-sql-driver/mysql"
)

type Config struct {
	Port  string
	MySQL *mysql.Config
}

var hostLabel = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?$`)

func validHost(host string) bool {
	if net.ParseIP(host) != nil {
		return true
	}
	name := strings.TrimSuffix(host, ".")
	if len(name) > 253 || (strings.Count(name, ".") == 3 && strings.Trim(name, "0123456789.") == "") {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if !hostLabel.MatchString(label) {
			return false
		}
	}
	return true
}

func Load() (Config, error) {
	for _, key := range []string{"PORT", "DB_HOST", "DB_PORT", "DB_USER", "DB_PASSWORD", "DB_NAME", "DB_TLS"} {
		if strings.TrimSpace(os.Getenv(key)) == "" {
			return Config{}, fmt.Errorf("задайте %s", key)
		}
	}
	for _, key := range []string{"PORT", "DB_PORT"} {
		port, err := strconv.ParseUint(os.Getenv(key), 10, 16)
		if err != nil || port == 0 {
			return Config{}, fmt.Errorf("%s должен быть числом от 1 до 65535", key)
		}
	}

	host := os.Getenv("DB_HOST")
	if !validHost(host) {
		return Config{}, errors.New("DB_HOST должен содержать только имя хоста или IP-адрес")
	}
	db := mysql.NewConfig()
	// Драйвер пишет сетевые адреса в stderr. Сервер сам регистрирует безопасную причину сбоя.
	db.Logger = &mysql.NopLogger{}
	db.User = os.Getenv("DB_USER")
	if strings.EqualFold(strings.TrimSpace(db.User), "root") {
		return Config{}, errors.New("в DB_USER укажите пользователя приложения вместо root")
	}
	db.Passwd = os.Getenv("DB_PASSWORD")
	db.DBName = os.Getenv("DB_NAME")
	db.Net = "tcp"
	db.Addr = net.JoinHostPort(host, os.Getenv("DB_PORT"))
	db.ParseTime = true
	db.Loc = time.UTC
	db.Params = map[string]string{"time_zone": "'+00:00'"}
	db.Timeout = 2 * time.Second
	db.ReadTimeout = 3 * time.Second
	db.WriteTimeout = 3 * time.Second
	switch os.Getenv("DB_TLS") {
	case "true":
		db.TLS = &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}
	case "false":
	default:
		return Config{}, errors.New("DB_TLS должен быть true или false")
	}
	return Config{Port: os.Getenv("PORT"), MySQL: db}, nil
}
