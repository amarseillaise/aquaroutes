//go:build examples

// End-to-end run of the real invoices routes-examples/*.pdf (not in git):
// go test -tags examples ./internal/core
package core

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"aquaroutes"
	"aquaroutes/internal/store"
)

// With the seed data every point of all four invoices resolves without asking the driver
// and without the brand websites; the route and outputs are built.
func TestExamplesEndToEnd(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	if loaded, err := aquaroutes.LoadSeed(ctx, st); err != nil || !loaded {
		t.Fatalf("стартовые данные: %v %v", loaded, err)
	}
	regions, err := aquaroutes.Regions()
	if err != nil {
		t.Fatal(err)
	}
	fm := &fakeMaps{}
	svc := New(Config{Depot: depot, TruckT: 10, PollInterval: time.Millisecond}, st, fm, regions, nil)
	views := make(chan View, 1)
	svc.Subscribe(func(v View) { views <- v })
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	go svc.Run(runCtx)

	for date, points := range map[string]int{"04_11_2026": 9, "09_11_2026": 28, "11_11_2026": 25, "16_11_2026": 9} {
		files, _ := filepath.Glob("../../routes-examples/*_" + date + ".pdf")
		if len(files) != 1 {
			t.Fatalf("PDF за %s: найдено %d файлов, нужен 1", date, len(files))
		}
		data, err := os.ReadFile(files[0])
		if err != nil {
			t.Fatal(err)
		}
		v, err := svc.Create(ctx, "tg:1", data)
		if err != nil {
			t.Fatal(err)
		}
		if v.Status != store.Running {
			q := v.Question
			if q != nil {
				t.Fatalf("%s: вопрос водителю: %s | %s — %s", date, q.Recipient, q.Address, q.Reason)
			}
			t.Fatalf("%s: %+v", date, v)
		}
		select {
		case v = <-views:
		case <-time.After(10 * time.Second):
			t.Fatalf("%s: маршрут не построен", date)
		}
		if v.Status != store.Done || len(fm.stops[len(fm.stops)-1]) != points || len(v.Output.PDF) == 0 {
			t.Fatalf("%s: %+v, точек в all-maps %d, ожидалось %d", date, v, len(fm.stops[len(fm.stops)-1]), points)
		}
		t.Logf("%s: %s", date, v.Output.Summary)
	}
}
