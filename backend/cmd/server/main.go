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
	"github.com/duos-space/hackathon/backend/internal/checkout"
	"github.com/duos-space/hackathon/backend/internal/config"
	"github.com/duos-space/hackathon/backend/internal/handler"
	"github.com/duos-space/hackathon/backend/internal/inventory"
	"github.com/duos-space/hackathon/backend/internal/notification"
	"github.com/duos-space/hackathon/backend/internal/payments"
	"github.com/duos-space/hackathon/backend/internal/repository"
	"github.com/duos-space/hackathon/backend/internal/service"
	"github.com/go-sql-driver/mysql"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

// DEMO_TIME задает часы расписания. Резервы, сессии, платежи и очередь
// всегда используют текущее время.
func scheduleClock(value string) (func() time.Time, error) {
	if value == "" {
		return time.Now, nil
	}
	fixed, err := time.Parse(time.RFC3339, value)
	if err != nil {
		return nil, errors.New("DEMO_TIME должен содержать время в формате RFC3339")
	}
	return func() time.Time { return fixed }, nil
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
	if len(os.Args) == 2 && os.Args[1] == "create-supervisor" {
		if err := createSupervisor(context.Background(), db, os.Stdin); err != nil {
			return errors.New("не удалось создать супервайзера, проверьте входной JSON, уникальность логина и миграции")
		}
		return nil
	}
	telephony, err := notification.TestTwilio(os.Getenv("TWILIO_TEST_ACCOUNT_SID"), os.Getenv("TWILIO_TEST_AUTH_TOKEN"))
	if err != nil {
		log.Print("Тестовая телефония отключена: проверьте настройки")
	}

	source, err := inventory.NewSource(os.Getenv("SUPPLIER_URL"), os.Getenv("SUPPLIER_TOKEN"))
	if err != nil {
		return err
	}
	routesCatalog, err := loadCatalog()
	if err != nil {
		log.Printf("Каталог недоступен: %v", err)
	}
	limits, err := config.LoadLimits()
	if err != nil {
		return err
	}
	supplier, err := inventory.NewReservations(os.Getenv("SUPPLIER_URL"), os.Getenv("SUPPLIER_TOKEN"))
	if err != nil {
		return err
	}
	provider, err := payments.New(os.Getenv("YOOKASSA_SHOP_ID"), os.Getenv("YOOKASSA_SECRET_KEY"), os.Getenv("YOOKASSA_RETURN_URL"))
	if err != nil {
		return err
	}
	wake := make(chan struct{}, 1)
	clock, err := scheduleClock(os.Getenv("DEMO_TIME"))
	if err != nil {
		return err
	}
	h, billing := billingRoutesAt(db, routesCatalog, source, limits, supplier, provider, wake, clock)
	dist, err := os.OpenRoot("../frontend/dist")
	if err == nil {
		defer dist.Close()
		h = withFrontend(h, dist.FS())
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if provider != nil {
		go billing.Run(ctx, wake)
	}
	if os.Getenv("SUPPLIER_URL") != "" {
		cleanup := repository.Checkout{Accounts: repository.Accounts{DB: db}, Supplier: supplier}
		go (repository.Cancellations{DB: db, Supplier: supplier}).Run(ctx)
		go cleanup.RunCleanup(ctx)
		go (repository.Issuance{Accounts: cleanup.Accounts, Supplier: supplier}).Run(ctx)
	}
	listener, err := net.Listen("tcp", ":"+cfg.Port)
	if err != nil {
		return err
	}
	log.Printf("HTTP-сервер слушает порт %s", cfg.Port)
	done := make(chan struct{})
	go func() {
		defer close(done)
		notification.Worker{DB: db, Provider: telephony}.Run(ctx)
	}()
	err = serve(ctx, listener, h)
	stop()
	<-done
	return err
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
	return routesWithInventory(db, versions, inventory.Demo)
}

func routesWithInventory(db *sql.DB, versions *catalog.Catalog, source inventory.Source) http.Handler {
	return routesWithLimits(db, versions, source, config.DefaultLimits(), nil)
}

func routesWithLimits(db *sql.DB, versions *catalog.Catalog, source inventory.Source, limits config.SessionLimits, supplier checkout.Supplier) http.Handler {
	h, _ := billingRoutes(db, versions, source, limits, supplier, nil, nil)
	return h
}

func billingRoutes(db *sql.DB, versions *catalog.Catalog, source inventory.Source, limits config.SessionLimits, supplier checkout.Supplier, provider payments.Provider, wake chan<- struct{}) (http.Handler, repository.Billing) {
	return billingRoutesAt(db, versions, source, limits, supplier, provider, wake, time.Now)
}

func billingRoutesAt(db *sql.DB, versions *catalog.Catalog, source inventory.Source, limits config.SessionLimits, supplier checkout.Supplier, provider payments.Provider, wake chan<- struct{}, clock func() time.Time) (http.Handler, repository.Billing) {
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
	game := service.Adventure{Catalog: versions, Inventory: source}
	sessions := repository.Sessions{Supplier: supplier, BoardingTime: clock, DB: db, CatalogVersion: versions.CurrentVersion(), ValidState: game.ValidState}
	accounts := handler.Accounts{Provider: provider, Wake: wake, Supplier: supplier, Game: game, Store: repository.Accounts{DB: db, Limits: limits, Games: sessions}, Events: &handler.AccessEvents{}}
	accounts.Register(mux)
	adventure := handler.Adventure{Store: sessions, Game: game}
	mux.Handle("/api/v1/", adventure.Handler())
	return mux, repository.Billing{Checkout: repository.Checkout{Accounts: accounts.Store, Game: game, Supplier: supplier}, Provider: provider}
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
