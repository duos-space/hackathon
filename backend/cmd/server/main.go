package main

import (
	"context"
	"database/sql"
	"errors"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/duos-space/hackathon/backend/internal/catalog"
	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/handler"
	"github.com/duos-space/hackathon/backend/internal/model"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/go-sql-driver/mysql"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	db, err := openDB(cfg.MySQL)
	if err != nil {
		return err
	}
	defer db.Close()

	routesCatalog, err := loadCatalog()
	if err != nil {
		log.Printf("Каталог недоступен: %v", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", ":"+cfg.Port)
	if err != nil {
		return err
	}
	log.Printf("HTTP-сервер слушает порт %s", cfg.Port)
	return serve(ctx, listener, routes(db, routesCatalog))
}

func loadCatalog() (*catalog.Catalog, error) {
	public, err := os.OpenRoot("../frontend/public")
	if err != nil {
		return nil, err
	}
	defer public.Close()
	return catalog.LoadBundled(public.FS())
}

func openDB(cfg *mysql.Config) (*sql.DB, error) {
	connector, err := mysql.NewConnector(cfg)
	if err != nil {
		return nil, errors.New("проверьте параметры подключения к MySQL")
	}
	db := sql.OpenDB(connector)
	db.SetMaxOpenConns(10)
	db.SetMaxIdleConns(5)
	db.SetConnMaxLifetime(3 * time.Minute)
	return db, nil
}

type routeCatalog interface {
	Ready() bool
	HasVersion(string) bool
	CurrentVersion() string
	Dictionaries(string) (model.Dictionaries, error)
}

func routes(db *sql.DB, versions routeCatalog) http.Handler {
	if versions == nil {
		versions = &catalog.Catalog{}
	}
	mux := http.NewServeMux()
	checkSchema := func(ctx context.Context) error {
		// Проверяем доступ к столбцам миграции даже на пустой БД, без чтения сессий.
		rows, err := db.QueryContext(ctx, `SELECT session_hash, revision, schema_version,
			catalog_version, state, created_at, updated_at FROM adventures LIMIT 0`)
		if err != nil {
			return err
		}
		return rows.Close()
	}
	mux.Handle("GET /health", handler.Health(checkSchema, versions.Ready))
	adventure := handler.Adventure{
		Store: repository.Sessions{
			DB: db, CatalogVersion: versions.CurrentVersion(),
			// До подключения игровых проекций обслуживаем только форму.
			ValidState: func(id string, state model.State) bool {
				return versions.HasVersion(id) && state == model.InitialState()
			},
		},
		Dictionaries: versions.Dictionaries,
	}
	mux.Handle("/api/v1/", adventure.Handler())
	return mux
}

func serve(ctx context.Context, listener net.Listener, h http.Handler) error {
	server := &http.Server{
		Handler:           h,
		ReadHeaderTimeout: 3 * time.Second,
		ReadTimeout:       10 * time.Second,
		WriteTimeout:      10 * time.Second,
		IdleTimeout:       60 * time.Second,
	}
	done := make(chan error, 1)
	go func() { done <- server.Serve(listener) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := server.Shutdown(shutdownCtx); err != nil {
			server.Close()
			return err
		}
		if err := <-done; !errors.Is(err, http.ErrServerClosed) {
			return err
		}
		return nil
	}
}
