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
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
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
	h := routes(db, routesCatalog)
	dist, err := os.OpenRoot("../frontend/dist")
	if err == nil {
		defer dist.Close()
		h = withFrontend(h, dist.FS())
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if err := checkRelease(db, routesCatalog); err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	listener, err := net.Listen("tcp", ":"+cfg.Port)
	if err != nil {
		return err
	}
	log.Printf("HTTP-сервер слушает порт %s", cfg.Port)
	return serve(ctx, listener, h)
}

// На стендах не открываем порт до проверки БД и версии каталога.
// При локальной разработке миграции по-прежнему можно выполнить после старта.
func checkRelease(db *sql.DB, versions *catalog.Catalog) error {
	target, hasTarget := os.LookupEnv("RELEASE_TARGET")
	catalogID, hasCatalog := os.LookupEnv("RELEASE_CATALOG")
	if !hasTarget && !hasCatalog {
		return nil
	}
	switch target {
	case "northflank":
		if os.Getenv("DB_TLS") != "true" {
			return errors.New("на Northflank обязателен TLS для MySQL")
		}
	case "yandex":
		if os.Getenv("DB_HOST") != "db" || os.Getenv("DB_PORT") != "3306" {
			return errors.New("на ВМ требуется MySQL в сети Compose")
		}
	default:
		return errors.New("неизвестный RELEASE_TARGET")
	}
	if versions == nil || !versions.Ready() || versions.CurrentVersion() != catalogID {
		return errors.New("каталог не соответствует выпуску")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := checkDatabase(ctx, db); err != nil {
		logDatabaseFailure(err)
		return errors.New("БД не готова к запуску")
	}
	if err := repository.CheckSessionWrites(ctx, db, catalogID); err != nil {
		logDatabaseFailure(err)
		return errors.New("не удалось проверить запись сессии")
	}
	return nil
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

func routes(db *sql.DB, versions *catalog.Catalog) http.Handler {
	if versions == nil {
		versions = &catalog.Catalog{}
	}
	mux := http.NewServeMux()
	checkSchema := func(ctx context.Context) error {
		err := checkDatabase(ctx, db)
		if err != nil {
			logDatabaseFailure(err)
		}
		return err
	}
	mux.Handle("GET /health", handler.Health(checkSchema, versions.Ready))
	game := service.Adventure{Catalog: versions}
	adventure := handler.Adventure{
		Store: repository.Sessions{
			DB: db, CatalogVersion: versions.CurrentVersion(), ValidState: game.ValidState,
		},
		Game: game,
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
