package handler

import (
	"context"
	"io"
	"log"
	"net/http"
	"time"
)

// Health проверяет схему БД и результат локальной валидации каталога.
func Health(checkSchema func(context.Context) error, catalogReady func() bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		defer cancel()

		if err := checkSchema(ctx); err == nil {
			switch {
			case catalogReady == nil:
				log.Print("Готовность: каталог не подключен")
			case !catalogReady():
				log.Print("Готовность: каталог не прошел проверку")
			default:
				io.WriteString(w, `{"status":"ok"}`)
				return
			}
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		io.WriteString(w, `{"code":"unavailable","message":"Сервис временно недоступен"}`)
	}
}
