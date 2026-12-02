package store

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"aquaroutes/internal/geo"
	"aquaroutes/internal/station"
)

func open(t *testing.T) *Store {
	t.Helper()
	s, err := Open(context.Background(), filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestStations(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	seed := []station.Station{
		{Brand: "gpn", Region: 50, Num: "43", Lat: 1, Lon: 1, Addr: "обл", ExtID: "a"},
		{Brand: "gpn", Region: 77, Num: "43", Lat: 2, Lon: 2, Addr: "Москва", ExtID: "b"},
		{Brand: "lk", Region: 69, Num: "69473", Lat: 3, Lon: 3, ExtID: "c"},
	}
	manual := []Manual{{AddrKey: "k", Addr: "адрес", Recipient: "Север Снаб", Lat: 4, Lon: 4, Src: "seed"}}
	if loaded, err := s.SeedIfEmpty(ctx, seed, manual); err != nil || !loaded {
		t.Fatalf("загрузка: %v %v", loaded, err)
	}
	if loaded, err := s.SeedIfEmpty(ctx, seed, manual); err != nil || loaded {
		t.Fatalf("повторная загрузка в непустую базу: %v %v", loaded, err)
	}

	got, err := s.Stations(ctx, "gpn", "43", station.Zone(77))
	if err != nil || len(got) != 2 {
		t.Fatalf("зона 50+77: %v %v", got, err)
	}

	// A fresh list replaces seed/web records; the driver's and the geocoder's records stay.
	if err := s.SaveStation(ctx, station.SrcDriver, "lk", 69, "69999", "адрес", geo.Point{Lat: 5, Lon: 5}); err != nil {
		t.Fatal(err)
	}
	if err := s.SaveStation(ctx, station.SrcGeocoder, "lk", 69, "69998", "адрес", geo.Point{Lat: 9, Lon: 9}); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceBrand(ctx, "lk", []station.Station{{Brand: "lk", Region: 69, Num: "69473", Lat: 6, Lon: 6}}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Stations(ctx, "lk", "69473", []int{69}); len(got) != 1 || got[0].Lat != 6 || got[0].Src != "web" {
		t.Fatalf("после обновления: %+v", got)
	}
	if got, _ := s.Stations(ctx, "lk", "69999", []int{69}); len(got) != 1 || got[0].Src != "driver" {
		t.Fatalf("водительская запись: %+v", got)
	}
	if got, _ := s.Stations(ctx, "lk", "69998", []int{69}); len(got) != 1 || got[0].Src != "geocoder" {
		t.Fatalf("запись геокодера: %+v", got)
	}
	// Entering again replaces the driver's previous record.
	if err := s.SaveStation(ctx, station.SrcDriver, "lk", 69, "69999", "адрес", geo.Point{Lat: 7, Lon: 7}); err != nil {
		t.Fatal(err)
	}
	if got, _ := s.Stations(ctx, "lk", "69999", []int{69}); len(got) != 1 || got[0].Lat != 7 {
		t.Fatalf("повторный ввод: %+v", got)
	}

	if m, err := s.Manual(ctx, "k"); err != nil || m == nil || m.Recipient != "Север Снаб" {
		t.Fatalf("ручная точка: %+v %v", m, err)
	}
	if m, err := s.Manual(ctx, "нет"); err != nil || m != nil {
		t.Fatalf("нет ручной точки: %+v %v", m, err)
	}
	if err := s.SaveManual(ctx, Manual{AddrKey: "k", Addr: "адрес", Recipient: "Север Снаб", Lat: 8, Lon: 8, Src: "driver"}); err != nil {
		t.Fatal(err)
	}
	if m, _ := s.Manual(ctx, "k"); m.Lat != 8 || m.Src != "driver" {
		t.Fatalf("обновлённая ручная точка: %+v", m)
	}
}

func TestJobs(t *testing.T) {
	ctx := context.Background()
	s := open(t)
	pts := []Point{
		{Seq: 1, Recipient: "A", Address: "a", Brand: "lk", Region: 69, Num: "1", State: Resolved, Lat: 1, Lon: 1},
		{Seq: 2, Recipient: "B", Address: "b", AddrKey: "b", State: Pending, Reason: "нет в справочнике"},
	}
	id, err := s.CreateJob(ctx, Job{Owner: "tg:1", Status: NeedsInput, Fingerprint: "fp", Doc: "{}"}, pts)
	if err != nil {
		t.Fatal(err)
	}
	if w, _ := s.Waiting(ctx, "tg:1"); w == nil || w.ID != id {
		t.Fatalf("ждущее задание: %+v", w)
	}
	pts[1].State, pts[1].Lat, pts[1].Lon = Resolved, 2, 2
	if err := s.UpdatePoint(ctx, id, pts[1]); err != nil {
		t.Fatal(err)
	}
	if err := s.SetStatus(ctx, id, Running, ""); err != nil {
		t.Fatal(err)
	}
	if r, _ := s.NextRunning(ctx); r == nil || r.ID != id {
		t.Fatalf("в работе: %+v", r)
	}
	if err := s.SetTask(ctx, id, "task-1"); err != nil {
		t.Fatal(err)
	}
	if done, _ := s.LastDone(ctx, "fp"); done != nil {
		t.Fatal("незавершённое задание не должно быть в кэше")
	}
	if err := s.Finish(ctx, id, `{"ok":true}`); err != nil {
		t.Fatal(err)
	}
	j, got, err := s.Job(ctx, id)
	if err != nil || j.Status != Done || j.TaskID != "task-1" || j.Result != `{"ok":true}` || len(got) != 2 || got[1].Lat != 2 {
		t.Fatalf("задание %+v, точки %+v, %v", j, got, err)
	}
	if done, _ := s.LastDone(ctx, "fp"); done == nil || done.ID != id {
		t.Fatalf("кэш: %+v", done)
	}

	id2, _ := s.CreateJob(ctx, Job{Owner: "tg:1", Status: NeedsInput, Fingerprint: "fp2", Doc: "{}"}, nil)
	if err := s.FailWaiting(ctx, "tg:1", "заменено новой накладной"); err != nil {
		t.Fatal(err)
	}
	if j, _, _ := s.Job(ctx, id2); j.Status != Failed || j.Error != "заменено новой накладной" {
		t.Fatalf("закрытое ждущее: %+v", j)
	}
	if j, _, _ := s.Job(ctx, 999); j != nil {
		t.Fatal("несуществующее задание")
	}
}

// A database of another schema version is an explicit error; a current one opens again.
func TestSchemaVersion(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "test.db")
	s, err := Open(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	s.Close()
	if s, err = Open(ctx, path); err != nil {
		t.Fatalf("повторное открытие: %v", err)
	}
	if _, err := s.db.ExecContext(ctx, `PRAGMA user_version = 0`); err != nil {
		t.Fatal(err)
	}
	s.Close()
	if _, err := Open(ctx, path); err == nil || !strings.Contains(err.Error(), "схема версии 0, а нужна 1: удалите базу") {
		t.Fatalf("старая схема: %v", err)
	}
}
