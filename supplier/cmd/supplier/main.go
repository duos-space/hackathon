package main

import (
	"context"
	"log"
	"net/http"
	"os"
	"time"

	"github.com/duos-space/hackathon/supplier"
)

func main() {
	token := os.Getenv("SUPPLIER_TOKEN")
	adminToken := os.Getenv("SUPPLIER_ADMIN_TOKEN")
	db, err := supplier.Open(os.Getenv("SUPPLIER_DB_ADDR"), os.Getenv("SUPPLIER_DB_PASSWORD"))
	if err != nil || len(token) < 32 || len(adminToken) < 32 || token == adminToken {
		log.Fatal("Проверьте настройки в supplier/.env")
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var routes int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM routes WHERE extra_adult_night_kopecks > 0").Scan(&routes); err != nil || routes != 3 {
		log.Fatal("Проверьте БД поставщика и миграции")
	}
	server := http.Server{
		Addr: "127.0.0.1:8081", Handler: supplier.Handler(db, token, adminToken),
		ReadTimeout: 5 * time.Second, WriteTimeout: 15 * time.Second, IdleTimeout: 30 * time.Second,
	}
	log.Print("Симулятор поставщика на ", server.Addr)
	log.Fatal(server.ListenAndServe())
}
