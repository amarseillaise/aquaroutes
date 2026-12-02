// aquaroutes turns a driver's 1C invoice PDF into an optimal route, a loading order and map links (SPEC.md).
package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/go-telegram/bot"

	"aquaroutes"
	"aquaroutes/internal/allmaps"
	"aquaroutes/internal/brands"
	"aquaroutes/internal/config"
	"aquaroutes/internal/core"
	"aquaroutes/internal/station"
	"aquaroutes/internal/store"
	"aquaroutes/internal/telegram"
)

func main() {
	if err := run(); err != nil {
		slog.Error(err.Error())
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		return fmt.Errorf("конфиг:\n%w", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	// Without the required all-maps tools there is nothing to work with, so fail at once (docs/all-maps-api.md, 3.4).
	am := allmaps.New(cfg.AllMaps.URL, cfg.AllMaps.Token)
	status, err := am.Status(ctx)
	if err != nil {
		return fmt.Errorf("all-maps %s: %w", cfg.AllMaps.URL, err)
	}
	if err := allmaps.CheckTools(status, allmaps.Required); err != nil {
		return fmt.Errorf("all-maps %s:\n%w", cfg.AllMaps.URL, err)
	}
	slog.Info("all-maps готов", "url", cfg.AllMaps.URL)

	st, err := store.Open(ctx, cfg.DBPath)
	if err != nil {
		return err
	}
	defer st.Close()
	loaded, err := aquaroutes.LoadSeed(ctx, st)
	if err != nil {
		return fmt.Errorf("стартовые данные: %w", err)
	}
	if loaded {
		slog.Info("стартовые данные загружены в пустую базу", "db", cfg.DBPath)
	}
	regions, err := aquaroutes.Regions()
	if err != nil {
		return err
	}

	client := &http.Client{}
	sources := map[string]core.Source{}
	for _, src := range brands.All() {
		sources[src.Brand] = func(ctx context.Context) ([]station.Station, error) { return src.Fetch(ctx, client, regions) }
	}
	svc := core.New(core.Config{Depot: cfg.Depot, TruckT: cfg.TruckT, PollInterval: 3 * time.Second}, st, am, regions, sources)

	tg := telegram.New(svc, cfg.Telegram.Allowed)
	b, err := bot.New(cfg.Telegram.Token, bot.WithDefaultHandler(tg.Handle))
	if err != nil {
		return fmt.Errorf("Telegram: %w", err)
	}
	tg.Bind(b)
	svc.Subscribe(tg.Notify)

	worker := make(chan error, 1)
	go func() { worker <- svc.Run(ctx) }()
	go b.Start(ctx)
	slog.Info("aquaroutes запущен", "telegram_ids", cfg.Telegram.Allowed)

	select {
	case <-ctx.Done():
		<-worker
		return nil
	case err := <-worker:
		if err == nil {
			err = errors.New("воркер остановился")
		}
		return err
	}
}
