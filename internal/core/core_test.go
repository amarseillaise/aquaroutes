package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"aquaroutes/internal/geo"
	"aquaroutes/internal/invoice"
	"aquaroutes/internal/maps"
	"aquaroutes/internal/station"
	"aquaroutes/internal/store"
)

var depot = geo.Point{Lat: 55.477931, Lon: 37.729563}

// fakeMaps is all-maps: the route visits points in reverse order, 1 km and 60 s per leg.
type fakeMaps struct {
	mu        sync.Mutex
	starts    int
	stops     [][]maps.Stop
	notFound  int           // how many first polls answer not_found
	failOnce  *maps.Failure // the first calculation fails
	down      error         // polling always fails
	searchErr error
	places    map[string][]maps.Place // geocoder answers by address
	geoErr    error
	geocodes  int
	orgs      map[string][]maps.Org // suggested organizations by search text
	orgErr    error
	located   map[string]geo.Point // organization points by uri
	searches  int
}

func (f *fakeMaps) StartOptimize(_ context.Context, d geo.Point, stops []maps.Stop, truckT float64) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if d != depot || truckT != 10 {
		return "", fmt.Errorf("депо %v, грузовик %v", d, truckT)
	}
	f.starts++
	f.stops = append(f.stops, stops)
	return fmt.Sprintf("t%d", f.starts), nil
}

func (f *fakeMaps) Task(_ context.Context, taskID string) (maps.TaskState, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.down != nil {
		return maps.TaskState{}, f.down
	}
	if f.notFound > 0 {
		f.notFound--
		return maps.TaskState{}, maps.ErrTaskNotFound
	}
	if f.failOnce != nil {
		fl := f.failOnce
		f.failOnce = nil
		return maps.TaskState{Failed: fl}, nil
	}
	stops := f.stops[len(f.stops)-1]
	r := &maps.Route{Attribution: "© участники OpenStreetMap"}
	prev := "depot"
	for i := len(stops) - 1; i >= 0; i-- {
		r.Order = append(r.Order, stops[i].ID)
		r.Legs = append(r.Legs, maps.Leg{From: prev, To: stops[i].ID, DistanceM: 1000, DurationS: 60})
		prev = stops[i].ID
	}
	r.Legs = append(r.Legs, maps.Leg{From: prev, To: "depot", DistanceM: 1000, DurationS: 60})
	r.DistanceM, r.DurationS = 1000*len(r.Legs), 60*len(r.Legs)
	return maps.TaskState{Route: r}, nil
}

func (f *fakeMaps) RouteLinks(_ context.Context, pts []geo.Point) ([]maps.Link, error) {
	if pts[0] != depot || pts[len(pts)-1] != depot {
		return nil, errors.New("ссылки: депо не в начале и не в конце")
	}
	if len(pts) <= 20 {
		return []maps.Link{{URL: "https://yandex.ru/maps/?rtext=all", From: 0, To: len(pts) - 1}}, nil
	}
	return []maps.Link{{URL: "https://yandex.ru/maps/?rtext=a", From: 0, To: 19}, {URL: "https://yandex.ru/maps/?rtext=b", From: 19, To: len(pts) - 1}}, nil
}

func (f *fakeMaps) SearchLink(_ context.Context, text string) (string, error) {
	if f.searchErr != nil {
		return "", f.searchErr
	}
	return "https://yandex.ru/maps/?text=" + text, nil
}

func (f *fakeMaps) Geocode(_ context.Context, address string) ([]maps.Place, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.geocodes++
	return f.places[address], f.geoErr
}

func (f *fakeMaps) Orgs(_ context.Context, text string) ([]maps.Org, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.searches++
	return f.orgs[text], f.orgErr
}

func (f *fakeMaps) Locate(_ context.Context, uri string) (geo.Point, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p, ok := f.located[uri]
	if !ok {
		return geo.Point{}, fmt.Errorf("неизвестный uri %s", uri)
	}
	return p, nil
}

type env struct {
	svc     *Service
	st      *store.Store
	maps    *fakeMaps
	fetches map[string]int
	views   chan View
}

func setup(t *testing.T, sources map[string]func() ([]station.Station, error)) *env {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	seed := []station.Station{
		{Brand: station.LK, Region: 69, Num: "69473", Lat: 56.93, Lon: 36.01, Addr: "Тверь"},
		{Brand: station.GPN, Region: 50, Num: "253", Lat: 54.73, Lon: 38.15},
		{Brand: station.GPN, Region: 77, Num: "253", Lat: 55.60, Lon: 37.50}, // the same number in Moscow
	}
	manual := []store.Manual{{AddrKey: station.AddrKey("142850, Московская обл, Малино п, АЗС ()"), Addr: "142850, Московская обл, Малино п, АЗС ()",
		Recipient: "Север Снаб=ООО", Lat: 55.11, Lon: 38.17, Src: station.SrcSeed}}
	if _, err := st.SeedIfEmpty(ctx, seed, manual); err != nil {
		t.Fatal(err)
	}
	rb, err := os.ReadFile("../../data/seed/regions.json")
	if err != nil {
		t.Fatal(err)
	}
	regions, err := station.LoadRegions(rb)
	if err != nil {
		t.Fatal(err)
	}
	e := &env{st: st, maps: &fakeMaps{}, fetches: map[string]int{}, views: make(chan View, 10)}
	src := map[string]Source{}
	for brand, fn := range sources {
		src[brand] = func(context.Context) ([]station.Station, error) { e.fetches[brand]++; return fn() }
	}
	e.svc = New(Config{Depot: depot, TruckT: 10, PollInterval: time.Millisecond}, st, e.maps, regions, src)
	e.svc.Subscribe(func(v View) { e.views <- v })
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() { e.svc.Run(runCtx); close(done) }()
	t.Cleanup(func() { cancel(); <-done })
	return e
}

func (e *env) next(t *testing.T) View {
	t.Helper()
	select {
	case v := <-e.views:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("нет уведомления от воркера")
		return View{}
	}
}

func doc(no string, rows ...[2]string) *invoice.Document {
	d := &invoice.Document{Driver: "Иванов И. И.", Invoices: []invoice.Invoice{{No: no, Date: "04.11.2026"}}}
	for i, r := range rows {
		d.Invoices[0].Rows = append(d.Invoices[0].Rows, invoice.Row{N: i + 1, Recipient: r[0], Address: r[1], Phone: "8-900", Places: 1, Mass: 1})
	}
	return d
}

var (
	lk     = [2]string{"Лукойл 69473 пн, чт Кл", "Тверская обл, Калининский р-н, Александровка д"}
	gpn253 = [2]string{"Газпромнефть-центр=253", "117588, Московская обл, Каширский р-н, ФАД - М4 \"Дон\", 127км + 600 м (слева) ()"}
	sever  = [2]string{"Север Снаб=ООО", "142850, Московская обл,  Малино п, АЗС ()"}
	rnNew  = [2]string{"РН-Тверь АЗC №4", "Тверская обл, Тверь г, Ореховая ул"}
	gpnNew = [2]string{"Газпромнефть-центр=999", "Московская обл, Трасса М-11, 75 км ( справа), АЗС ()"}
	franch = [2]string{"СПАРТИВЕНТО=ООО №12485( Франшиза ГПН)", "Москва г, пос. Щаповское, д. Троицкое, дом № 2Б ()"}
)

// Points resolve from the database, the manual points and a fresh brand list; the route is built; a repeat comes from the cache.
func TestCreateRouteAndCache(t *testing.T) {
	ctx := context.Background()
	e := setup(t, map[string]func() ([]station.Station, error){
		station.RN: func() ([]station.Station, error) {
			return []station.Station{{Brand: station.RN, Region: 69, Num: "4", Lat: 56.85, Lon: 35.90}}, nil
		},
	})
	d := doc("100", lk, gpn253, sever, rnNew, lk) // a row with the same address is the same point
	v, err := e.svc.create(ctx, "tg:1", d)
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != store.Running || v.Question != nil {
		t.Fatalf("все точки определены, ожидалось running: %+v", v)
	}
	if e.fetches[station.RN] != 1 {
		t.Fatalf("список Роснефти скачан %d раз", e.fetches[station.RN])
	}
	done := e.next(t)
	if done.Status != store.Done || done.Output == nil {
		t.Fatalf("итог %+v", done)
	}
	stops := e.maps.stops[0]
	if len(stops) != 4 || stops[1].Lat != 54.73 { // GPN-253 from the region, not the Moscow one
		t.Fatalf("точки в all-maps %+v", stops)
	}
	out := done.Output
	// The fake route is reversed: Rosneft No. 4 is first, Lukoil is last.
	// The list for the warehouse is in route order, matching the PDF; an unbranded point is named by its recipient.
	if want := "На среду 04.11.2026. Накладная №100\n\n1. Роснефть №4\n2. Север Снаб=ООО\n3. Газпромнефть №253\n4. Лукойл №69473\n\nГрузить с последнего"; out.Loading != want {
		t.Errorf("погрузка:\n%s", out.Loading)
	}
	if !strings.Contains(out.Links, "https://yandex.ru/maps/?rtext=all") || out.FileName != "Маршрут 04.11.2026.pdf" || len(out.PDF) < 1000 {
		t.Errorf("выходы: %q %q %d", out.Links, out.FileName, len(out.PDF))
	}
	if out.Summary != "Накладная № 100 от 04.11.2026: 4 точки, 5,0 км, 5 мин" {
		t.Errorf("сводка %q", out.Summary)
	}

	again, err := e.svc.create(ctx, "tg:1", doc("100", lk, gpn253, sever, rnNew, lk))
	if err != nil {
		t.Fatal(err)
	}
	if again.Status != store.Done || again.CachedAt.IsZero() || again.JobID != done.JobID || e.maps.starts != 1 {
		t.Fatalf("повтор не из кэша: %+v, расчётов %d", again, e.maps.starts)
	}
}

// One address written with different recipients: the station comes from the branded spelling;
// spellings of different stations are an error naming the rows.
func TestPointRecipients(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	concept := [2]string{"КОНЦЕПТ=ООО (Лукойл 69473 чт)", lk[1]}
	v, err := e.svc.create(ctx, "tg:1", doc("100", concept, lk, sever))
	if err != nil {
		t.Fatal(err)
	}
	if v.Status != store.Running {
		t.Fatalf("ожидалось running: %+v", v)
	}
	done := e.next(t)
	if stops := e.maps.stops[0]; len(stops) != 2 || stops[0].Lat != 56.93 {
		t.Fatalf("точки в all-maps %+v", stops)
	}
	if !strings.Contains(done.Output.Loading, ". Лукойл №69473\n") {
		t.Errorf("погрузка:\n%s", done.Output.Loading)
	}

	tn := [2]string{"Татнефть-АЗС-Запад №321", lk[1]}
	v, err = e.svc.create(ctx, "tg:1", doc("101", lk, concept, tn))
	if err != nil {
		t.Fatal(err)
	}
	want := "Накладная: у адреса «Тверская обл, Калининский р-н, Александровка д» получатели разных станций: " +
		"«Лукойл 69473 пн, чт Кл» (накладная 101, № п/п 1) и «Татнефть-АЗС-Запад №321» (накладная 101, № п/п 3)"
	if v.Status != store.Failed || v.Error != want {
		t.Fatalf("итог %+v\nожидалась ошибка %s", v, want)
	}
}

// Questions one point at a time: answer checks, saved coordinates, skip → "Вне маршрута" (off route).
func TestQuestions(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	v, err := e.svc.create(ctx, "tg:1", doc("200", gpnNew, lk, franch))
	if err != nil {
		t.Fatal(err)
	}
	q := v.Question
	if v.Status != store.NeedsInput || q == nil || q.Seq != 1 {
		t.Fatalf("первый вопрос: %+v %+v", v, q)
	}
	if !strings.Contains(q.Reason, "АЗС Газпромнефть №999 нет в базе (список Газпромнефть не обновляется).") || q.SearchURL != "https://yandex.ru/maps/?text="+q.Recipient+" "+q.Address {
		t.Fatalf("вопрос: %+v", q)
	}
	if p, _ := e.svc.Pending(ctx, "tg:1"); p == nil || p.Question.Seq != 1 {
		t.Fatalf("ждущее задание: %+v", p)
	}

	var ie *InputError
	if _, err := e.svc.Answer(ctx, v.JobID, 1, Answer{Point: geo.Point{Lat: 43.1, Lon: 131.9}}); !errors.As(err, &ie) || !strings.Contains(ie.Msg, "дальше 1000 км") {
		t.Fatalf("Владивосток принят: %v", err)
	}
	if _, err := e.svc.Answer(ctx, v.JobID, 3, Answer{Skip: true}); !errors.As(err, &ie) {
		t.Fatalf("ответ не на тот вопрос принят: %v", err)
	}
	v, err = e.svc.Answer(ctx, v.JobID, 1, Answer{Point: geo.Point{Lat: 56.2037, Lon: 36.8238}})
	if err != nil || v.Question == nil || v.Question.Seq != 3 || v.Question.Reason != "Точка без бренда, её нет в справочнике. Геокодер не нашёл дом. Поиск организаций не нашёл АЗС." {
		t.Fatalf("второй вопрос: %+v %v", v.Question, err)
	}
	v, err = e.svc.Answer(ctx, v.JobID, 3, Answer{Skip: true})
	if err != nil || v.Status != store.Running {
		t.Fatalf("после пропуска: %+v %v", v, err)
	}
	done := e.next(t)
	if done.Status != store.Done || !strings.Contains(done.Output.Loading, "Вне маршрута, грузить в самую последнюю очередь:\n\n• СПАРТИВЕНТО=ООО №12485( Франшиза ГПН)") || len(e.maps.stops[0]) != 2 {
		t.Fatalf("итог %+v", done)
	}

	// Driver coordinates are saved: another invoice does not ask about GPN-999 again, but asks about the skipped point.
	v, err = e.svc.create(ctx, "tg:1", doc("201", gpnNew, franch))
	if err != nil || v.Question == nil || v.Question.Seq != 2 {
		t.Fatalf("новая накладная: %+v %v", v, err)
	}
}

func TestParseAnswer(t *testing.T) {
	if a, err := ParseAnswer(" Пропустить "); err != nil || !a.Skip {
		t.Errorf("пропуск: %+v %v", a, err)
	}
	if a, err := ParseAnswer("55.123456, 37.123456"); err != nil || a.Point != (geo.Point{Lat: 55.123456, Lon: 37.123456}) {
		t.Errorf("координаты: %+v %v", a, err)
	}
	var ie *InputError
	if _, err := ParseAnswer("Тверь, Ореховая 120"); !errors.As(err, &ie) {
		t.Errorf("адрес принят: %v", err)
	}
}

func TestSourceFailureReason(t *testing.T) {
	e := setup(t, map[string]func() ([]station.Station, error){
		station.RN: func() ([]station.Station, error) { return nil, errors.New("rn: HTTP 503") },
	})
	v, err := e.svc.create(context.Background(), "tg:1", doc("300", rnNew))
	if err != nil || v.Question == nil || !strings.Contains(v.Question.Reason, "свежий список не скачался: rn: HTTP 503") {
		t.Fatalf("%+v %v", v.Question, err)
	}
}

// all-maps lost the task → the same request is sent again.
func TestTaskNotFoundResubmits(t *testing.T) {
	e := setup(t, nil)
	e.maps.notFound = 1
	if _, err := e.svc.create(context.Background(), "tg:1", doc("400", lk)); err != nil {
		t.Fatal(err)
	}
	if v := e.next(t); v.Status != store.Done || e.maps.starts != 2 {
		t.Fatalf("%+v, расчётов %d", v, e.maps.starts)
	}
}

// A failure on a specific point goes back to the driver to check coordinates, then the route is built.
func TestPointFailureReasks(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	e.maps.failOnce = &maps.Failure{Code: "no_route", Message: "До точки нет пути.", PointIDs: []string{"p2"}}
	if _, err := e.svc.create(ctx, "tg:1", doc("500", lk, gpn253)); err != nil {
		t.Fatal(err)
	}
	v := e.next(t)
	if v.Status != store.NeedsInput || v.Question == nil || v.Question.Seq != 2 || !strings.Contains(v.Question.Reason, "no_route") {
		t.Fatalf("переспрос: %+v %+v", v, v.Question)
	}
	if _, err := e.svc.Answer(ctx, v.JobID, 2, Answer{Point: geo.Point{Lat: 54.74, Lon: 38.16}}); err != nil {
		t.Fatal(err)
	}
	if v := e.next(t); v.Status != store.Done {
		t.Fatalf("%+v", v)
	}
	// Entered coordinates win over the list: next time GPN-253 comes from the driver.
	got, _ := e.st.Stations(ctx, station.GPN, "253", station.Zone(50))
	if c, n := station.Match(got, 50); n != 1 || c.Lat != 54.74 {
		t.Fatalf("станция после ввода водителя: %+v %d", c, n)
	}
}

func TestAllMapsDown(t *testing.T) {
	e := setup(t, nil)
	e.maps.down = errors.New("connection refused")
	if _, err := e.svc.create(context.Background(), "tg:1", doc("600", lk)); err != nil {
		t.Fatal(err)
	}
	if v := e.next(t); v.Status != store.Failed || !strings.Contains(v.Error, "all-maps недоступен: connection refused") {
		t.Fatalf("%+v", v)
	}
}

func TestSearchLinkDownFailsJob(t *testing.T) {
	e := setup(t, nil)
	e.maps.searchErr = errors.New("connection refused")
	v, err := e.svc.create(context.Background(), "tg:1", doc("650", gpnNew))
	if err != nil || v.Status != store.Failed || !strings.Contains(v.Error, "ссылку поиска") {
		t.Fatalf("%+v %v", v, err)
	}
}

// After a restart the worker keeps polling the task it already started instead of starting a new one.
func TestResumeRunning(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	e.maps.stops = [][]maps.Stop{{{ID: "p1", Point: geo.Point{Lat: 56.93, Lon: 36.01}}}}
	// A job that was already in all-maps before the restart: running with a task_id.
	id, err := e.st.CreateJob(ctx, store.Job{Owner: "tg:1", Status: store.NeedsInput, Fingerprint: "fp", Doc: `{"Invoices":[{"No":"700","Date":"04.11.2026"}],"Driver":"И"}`},
		[]store.Point{{Seq: 1, Recipient: lk[0], Address: lk[1], State: store.Resolved, Lat: 56.93, Lon: 36.01}})
	if err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetTask(ctx, id, "t-before-restart"); err != nil {
		t.Fatal(err)
	}
	if err := e.st.SetStatus(ctx, id, store.Running, ""); err != nil {
		t.Fatal(err)
	}
	e.svc.wakeWorker()
	if v := e.next(t); v.Status != store.Done || v.JobID != id || e.maps.starts != 0 {
		t.Fatalf("%+v, новых расчётов %d", v, e.maps.starts)
	}
}

func TestNewInvoiceReplacesWaiting(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	a, _ := e.svc.create(ctx, "tg:1", doc("800", gpnNew))
	b, _ := e.svc.create(ctx, "tg:1", doc("801", franch))
	j, _, _ := e.st.Job(ctx, a.JobID)
	if j.Status != store.Failed || j.Error != "Заменено новой накладной." || b.Status != store.NeedsInput {
		t.Fatalf("старое %+v, новое %+v", j, b)
	}
	if _, err := e.svc.Answer(ctx, a.JobID, 1, Answer{Skip: true}); err == nil {
		t.Fatal("ответ закрытому заданию принят")
	}
}

func TestLimits(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	v, _ := e.svc.create(ctx, "tg:1", doc("900", franch))
	if v, _ = e.svc.Answer(ctx, v.JobID, 1, Answer{Skip: true}); v.Status != store.Failed || !strings.Contains(v.Error, "Все точки пропущены") {
		t.Fatalf("все пропущены: %+v", v)
	}
	var rows [][2]string
	for i := 0; i < MaxStops+1; i++ {
		rows = append(rows, [2]string{"Лукойл 69473", fmt.Sprintf("Тверская обл, дом %d", i)})
	}
	if v, _ := e.svc.create(ctx, "tg:1", doc("901", rows...)); v.Status != store.Failed || !strings.Contains(v.Error, "Точек в маршруте 31") {
		t.Fatalf("больше 30: %+v", v)
	}
}

func TestCreateRejectsNonInvoice(t *testing.T) {
	e := setup(t, nil)
	v, err := e.svc.Create(context.Background(), "tg:1", []byte("not a pdf"))
	if err != nil || v.Status != store.Failed || v.JobID != 0 || !strings.HasPrefix(v.Error, "Это не похоже на «Накладную на перевозку» 1С") {
		t.Fatalf("%+v %v", v, err)
	}
}

// A point missing from the database is taken from the geocoder only if it matched a single house
// near the depot; the point is saved, so the next invoice does not geocode it again.
// Otherwise the driver is asked, and the reason says why.
func TestGeocoder(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	house := geo.Point{Lat: 55.414761, Lon: 38.264072}
	stop := [2]string{"Стопэкспресс=ООО(АЗС №231)", "Московская обл, Бронницы г, Льва Толстого ул, дом № 16, АЗС"}
	e.maps.places = map[string][]maps.Place{
		stop[1]:   {{Point: house, Exact: true}, {Point: geo.Point{Lat: 61.31, Lon: 73.28}}},
		gpnNew[1]: {{Point: geo.Point{Lat: 54.9, Lon: 37.5}, Exact: true}},
	}
	v, err := e.svc.create(ctx, "tg:1", doc("300", stop, gpnNew))
	if err != nil || v.Status != store.Running {
		t.Fatalf("точки не взяты из геокодера: %+v %v", v, err)
	}
	e.next(t)
	if stops := e.maps.stops[0]; stops[0].Point != house || stops[1].Lat != 54.9 {
		t.Fatalf("точки в all-maps %+v", stops)
	}
	if m, _ := e.st.Manual(ctx, station.AddrKey(stop[1])); m == nil || m.Src != station.SrcGeocoder {
		t.Fatalf("ручная точка от геокодера: %+v", m)
	}
	if c, _ := e.st.Stations(ctx, station.GPN, "999", []int{50, 77}); len(c) != 1 || c[0].Src != station.SrcGeocoder {
		t.Fatalf("станция от геокодера: %+v", c)
	}
	if v, err = e.svc.create(ctx, "tg:1", doc("301", gpnNew, stop)); err != nil || v.Status != store.Running || e.maps.geocodes != 2 {
		t.Fatalf("сохранённые точки геокодированы снова: %+v %v, запросов %d", v, err, e.maps.geocodes)
	}
	e.next(t)

	for i, tc := range []struct {
		places []maps.Place
		err    error
		reason string
	}{
		{nil, nil, "Геокодер не нашёл дом."},
		{[]maps.Place{{Point: geo.Point{Lat: 55.5, Lon: 37.5}}}, nil, "Геокодер не нашёл дом."},
		{[]maps.Place{{Point: house, Exact: true}, {Point: geo.Point{Lat: 55.3, Lon: 38.6}, Exact: true}}, nil, "Геокодер нашёл домов: 2."},
		{[]maps.Place{{Point: geo.Point{Lat: 43.1, Lon: 131.9}, Exact: true}}, nil, "Геокодер нашёл дом в 6427 км от депо."},
		{nil, errors.New("quota_exhausted"), "Геокодер не ответил: quota_exhausted."},
	} {
		addr := fmt.Sprintf("Москва г, Тверская ул, дом № %d", i+1)
		e.maps.places, e.maps.geoErr = map[string][]maps.Place{addr: tc.places}, tc.err
		v, err := e.svc.create(ctx, "tg:1", doc(fmt.Sprint(400+i), [2]string{"Север Снаб=ООО", addr}))
		if err != nil || v.Question == nil || v.Question.Reason != "Точка без бренда, её нет в справочнике. "+tc.reason+" Поиск организаций не нашёл АЗС." {
			t.Errorf("%s: %+v %v", tc.reason, v.Question, err)
		}
	}
}

// A point the geocoder cannot place is searched as an organization by recipient and address,
// as in the Yandex Maps search box; only a single fuel station is taken.
func TestSuggest(t *testing.T) {
	ctx := context.Background()
	e := setup(t, nil)
	fuel := geo.Point{Lat: 55.022875, Lon: 44.50224}
	pt := [2]string{"Гладков Е.С.=ИП (Франшиза ГПН) №345", "Нижегородская обл, Лукояновский р-н, трасса Н.Новгород-Саранск"}
	post := maps.Org{Tags: []string{"business", "post office"}, URI: "post"} // brought up by the postcode
	e.maps.orgs = map[string][]maps.Org{pt[0] + " " + pt[1]: {post, {Tags: []string{"business", "gasstation"}, URI: "fuel"}}}
	e.maps.located = map[string]geo.Point{"fuel": fuel, "post": {Lat: 55.03, Lon: 44.49}, "far": {Lat: 43.1, Lon: 131.9}}
	v, err := e.svc.create(ctx, "tg:1", doc("500", pt))
	if err != nil || v.Status != store.Running {
		t.Fatalf("точка не взята из поиска организаций: %+v %v", v, err)
	}
	e.next(t)
	if stops := e.maps.stops[0]; stops[0].Point != fuel {
		t.Fatalf("точки в all-maps %+v", stops)
	}
	if m, _ := e.st.Manual(ctx, station.AddrKey(pt[1])); m == nil || m.Src != station.SrcGeocoder || m.Lat != fuel.Lat {
		t.Fatalf("ручная точка из поиска организаций: %+v", m)
	}
	if v, err = e.svc.create(ctx, "tg:1", doc("501", pt)); err != nil || v.Status != store.Running || e.maps.searches != 1 {
		t.Fatalf("сохранённая точка искалась снова: %+v %v, поисков %d", v, err, e.maps.searches)
	}
	e.next(t)

	gas := func(uris ...string) []maps.Org {
		var l []maps.Org
		for _, u := range uris {
			l = append(l, maps.Org{Tags: []string{"business", "gasstation"}, URI: u})
		}
		return l
	}
	for i, tc := range []struct {
		orgs   []maps.Org
		err    error
		reason string
	}{
		{nil, nil, "Поиск организаций не нашёл АЗС."},
		{[]maps.Org{post}, nil, "Поиск организаций не нашёл АЗС."},
		{gas("fuel", "fuel2"), nil, "Поиск организаций нашёл АЗС: 2."},
		{gas("far"), nil, "Поиск организаций нашёл АЗС в 6427 км от депо."},
		{gas("lost"), nil, "Поиск организаций не ответил: неизвестный uri lost."},
		{nil, errors.New("quota_exhausted"), "Поиск организаций не ответил: quota_exhausted."},
	} {
		addr := fmt.Sprintf("Москва г, Тверская ул, дом № %d", 10+i)
		e.maps.orgs, e.maps.orgErr = map[string][]maps.Org{"Север Снаб=ООО " + addr: tc.orgs}, tc.err
		v, err := e.svc.create(ctx, "tg:1", doc(fmt.Sprint(600+i), [2]string{"Север Снаб=ООО", addr}))
		if err != nil || v.Question == nil || v.Question.Reason != "Точка без бренда, её нет в справочнике. Геокодер не нашёл дом. "+tc.reason {
			t.Errorf("%s: %+v %v", tc.reason, v.Question, err)
		}
	}
}
