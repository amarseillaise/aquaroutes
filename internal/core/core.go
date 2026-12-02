// Package core — задания: накладная → координаты точек → маршрут → выходы (SPEC.md, раздел 6).
// Ядро не знает об интерфейсе пользователя: адаптеры вызывают Create, Answer, Pending
// и получают уведомления через Subscribe.
package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"aquaroutes/internal/geo"
	"aquaroutes/internal/invoice"
	"aquaroutes/internal/maps"
	"aquaroutes/internal/report"
	"aquaroutes/internal/station"
	"aquaroutes/internal/store"
)

// MaxStops — сколько точек принимает оптимизация all-maps.
const MaxStops = 30

// MaxDepotDistance — дальше от депо координаты водителя не принимаются.
const MaxDepotDistance = 1000_000.0

type Config struct {
	Depot        geo.Point
	TruckT       float64
	PollInterval time.Duration // опрос задачи all-maps
}

// Source — свежий список станций бренда (internal/brands).
type Source func(ctx context.Context) ([]station.Station, error)

type Service struct {
	cfg     Config
	store   *store.Store
	maps    maps.Maps
	regions *station.Regions
	sources map[string]Source

	mu   sync.Mutex // переходы состояний заданий
	wake chan struct{}

	subsMu sync.Mutex
	subs   []func(View)
}

func New(cfg Config, st *store.Store, m maps.Maps, regions *station.Regions, sources map[string]Source) *Service {
	return &Service{cfg: cfg, store: st, maps: m, regions: regions, sources: sources, wake: make(chan struct{}, 1)}
}

// View — состояние задания для адаптера.
type View struct {
	JobID    int64 // 0 — задание не создано (документ не разобран)
	Owner    string
	Status   string // store.NeedsInput | Running | Done | Failed
	Question *Question
	Output   *Output
	Error    string
	CachedAt time.Time // не нулевое — результат из кэша, накладная уже считалась
}

// Question — ненайденная точка, координаты которой нужны от водителя.
type Question struct {
	JobID                              int64
	Seq                                int
	Index, Total                       int // номер вопроса и сколько всего точек пришлось уточнять
	Recipient, Address, Phone, Comment string
	Reason                             string
	SearchURL                          string
}

// Output — три выхода задания (SPEC.md, раздел 5).
type Output struct {
	Summary  string
	FileName string
	PDF      []byte
	Loading  string
	Links    string
}

// InputError — ответ водителя не принят; адаптер показывает причину и повторяет вопрос.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Answer — координаты точки или пропуск.
type Answer struct {
	Skip  bool
	Point geo.Point
}

// ParseAnswer — «55.123456, 37.123456» или «пропустить».
func ParseAnswer(text string) (Answer, error) {
	if strings.EqualFold(strings.TrimSpace(text), "пропустить") {
		return Answer{Skip: true}, nil
	}
	p, err := geo.Parse(text)
	if err != nil {
		return Answer{}, &InputError{err.Error() + " или «пропустить»"}
	}
	return Answer{Point: p}, nil
}

// header — шапка накладной в задании.
type header struct {
	Invoices []report.Invoice
	Driver   string
}

func (s *Service) Subscribe(fn func(View)) {
	s.subsMu.Lock()
	defer s.subsMu.Unlock()
	s.subs = append(s.subs, fn)
}

func (s *Service) notify(v View) {
	s.subsMu.Lock()
	subs := slices.Clone(s.subs)
	s.subsMu.Unlock()
	for _, fn := range subs {
		fn(v)
	}
}

func (s *Service) wakeWorker() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// Create — новое задание по PDF-накладной.
func (s *Service) Create(ctx context.Context, owner string, pdf []byte) (View, error) {
	doc, err := invoice.Parse(pdf)
	if err != nil {
		return View{Owner: owner, Status: store.Failed, Error: "Это не похоже на «Накладную на перевозку» 1С: " + err.Error()}, nil
	}
	return s.create(ctx, owner, doc)
}

func (s *Service) create(ctx context.Context, owner string, doc *invoice.Document) (View, error) {
	pts, err := doc.Points()
	if err != nil {
		return View{Owner: owner, Status: store.Failed, Error: "Накладная: " + err.Error()}, nil
	}
	if len(pts) == 0 {
		return View{Owner: owner, Status: store.Failed, Error: "В накладной нет ни одной точки с адресом."}, nil
	}
	key := s.key(doc)

	s.mu.Lock()
	defer s.mu.Unlock()
	if j, err := s.store.LastDone(ctx, key); err != nil || j != nil {
		if err != nil {
			return View{}, err
		}
		v, err := s.present(ctx, j.ID)
		v.CachedAt = j.UpdatedAt
		return v, err
	}
	if err := s.store.FailWaiting(ctx, owner, "Заменено новой накладной."); err != nil {
		return View{}, err
	}
	jps, err := s.resolve(ctx, pts)
	if err != nil {
		return View{}, err
	}
	h := header{Driver: doc.Driver}
	for _, inv := range doc.Invoices {
		h.Invoices = append(h.Invoices, report.Invoice{No: inv.No, Date: inv.Date})
	}
	hb, _ := json.Marshal(h)
	id, err := s.store.CreateJob(ctx, store.Job{Owner: owner, Status: store.NeedsInput, Fingerprint: key, Doc: string(hb)}, jps)
	if err != nil {
		return View{}, err
	}
	if err := s.advance(ctx, id); err != nil {
		return View{}, err
	}
	return s.present(ctx, id)
}

// key — ключ кэша: содержимое накладной, депо и грузовик (SPEC.md, раздел 6).
func (s *Service) key(doc *invoice.Document) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%g", doc.Fingerprint(), s.cfg.Depot, s.cfg.TruckT))
	return hex.EncodeToString(sum[:])
}

// resolve определяет координаты точек: база → свежий список бренда → вопрос водителю (SPEC.md, 3.4).
func (s *Service) resolve(ctx context.Context, pts []invoice.Point) ([]store.Point, error) {
	refreshed := map[string]error{} // бренд → ошибка обновления; есть ключ — уже обновляли
	out := make([]store.Point, len(pts))
	for i, p := range pts {
		jp := store.Point{Seq: i + 1, Recipient: p.Recipient, Address: p.Address, Phone: p.Phone, Comment: p.Comment, State: store.Pending}
		id, branded := station.Identify(p.Recipient)
		if !branded {
			jp.AddrKey = station.AddrKey(p.Address)
			m, err := s.store.Manual(ctx, jp.AddrKey)
			if err != nil {
				return nil, err
			}
			if m != nil {
				jp.State, jp.Lat, jp.Lon = store.Resolved, m.Lat, m.Lon
			} else {
				jp.Reason = "Точка без бренда, её нет в справочнике."
			}
			out[i] = jp
			continue
		}
		jp.Brand, jp.Num, jp.Region = id.Brand, id.Num, s.regions.Detect(p.Address)
		c, n, err := s.lookup(ctx, jp)
		if err != nil {
			return nil, err
		}
		src, hasSource := s.sources[id.Brand]
		if n != 1 && hasSource {
			if _, done := refreshed[id.Brand]; !done {
				list, ferr := src(ctx)
				if ferr == nil {
					if err := s.store.ReplaceBrand(ctx, id.Brand, list); err != nil {
						return nil, err
					}
				}
				refreshed[id.Brand] = ferr
			}
			if refreshed[id.Brand] == nil {
				if c, n, err = s.lookup(ctx, jp); err != nil {
					return nil, err
				}
			}
		}
		if n == 1 {
			jp.State, jp.Lat, jp.Lon = store.Resolved, c.Lat, c.Lon
		} else {
			jp.Reason = s.reason(jp, n, hasSource, refreshed[id.Brand])
		}
		out[i] = jp
	}
	return out, nil
}

func (s *Service) lookup(ctx context.Context, p store.Point) (station.Candidate, int, error) {
	cands, err := s.store.Stations(ctx, p.Brand, p.Num, station.Zone(p.Region))
	if err != nil {
		return station.Candidate{}, 0, err
	}
	c, n := station.Match(cands, p.Region)
	return c, n, nil
}

func (s *Service) reason(p store.Point, n int, hasSource bool, refreshErr error) string {
	name := fmt.Sprintf("АЗС %s №%s", station.BrandName[p.Brand], p.Num)
	var r string
	switch {
	case n > 1:
		r = fmt.Sprintf("В базе %d станции «%s» — непонятно, какая.", n, name)
	case !hasSource:
		r = fmt.Sprintf("%s нет в базе (список %s не обновляется).", name, station.BrandName[p.Brand])
	case refreshErr != nil:
		r = fmt.Sprintf("%s нет в базе, а свежий список не скачался: %v.", name, refreshErr)
	default:
		r = fmt.Sprintf("%s нет и в свежем списке %s.", name, station.BrandName[p.Brand])
	}
	if p.Region == 0 {
		r += " Регион в адресе не определился."
	}
	return r
}

// advance — после изменения точек: есть ненайденные — ждём ответа; иначе строим маршрут.
func (s *Service) advance(ctx context.Context, id int64) error {
	_, pts, err := s.store.Job(ctx, id)
	if err != nil {
		return err
	}
	resolved := 0
	for _, p := range pts {
		switch p.State {
		case store.Pending:
			return s.store.SetStatus(ctx, id, store.NeedsInput, "")
		case store.Resolved:
			resolved++
		}
	}
	switch {
	case resolved == 0:
		return s.store.SetStatus(ctx, id, store.Failed, "Все точки пропущены — маршрут строить не из чего.")
	case resolved > MaxStops:
		return s.store.SetStatus(ctx, id, store.Failed, fmt.Sprintf("Точек в маршруте %d, а all-maps принимает не больше %d.", resolved, MaxStops))
	}
	if err := s.store.SetStatus(ctx, id, store.Running, ""); err != nil {
		return err
	}
	s.wakeWorker()
	return nil
}

// Pending — задание владельца, ждущее ответа; nil — нет такого.
func (s *Service) Pending(ctx context.Context, owner string) (*View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, err := s.store.Waiting(ctx, owner)
	if err != nil || j == nil {
		return nil, err
	}
	v, err := s.present(ctx, j.ID)
	return &v, err
}

// Answer — ответ водителя на вопрос о точке seq задания jobID.
func (s *Service) Answer(ctx context.Context, jobID int64, seq int, a Answer) (View, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	j, pts, err := s.store.Job(ctx, jobID)
	if err != nil {
		return View{}, err
	}
	if j == nil || j.Status != store.NeedsInput {
		return View{}, &InputError{"Это задание уже не ждёт ответа."}
	}
	cur := firstPending(pts)
	if cur == nil || cur.Seq != seq {
		return View{}, &InputError{"Этот вопрос уже не актуален."}
	}
	if a.Skip {
		cur.State = store.Skipped
	} else {
		if d := geo.Distance(s.cfg.Depot, a.Point); d > MaxDepotDistance {
			return View{}, &InputError{fmt.Sprintf("Точка в %.0f км от депо — дальше %.0f км. Проверьте координаты.", d/1000, MaxDepotDistance/1000)}
		}
		if cur.Brand != "" {
			err = s.store.SaveDriverStation(ctx, cur.Brand, cur.Region, cur.Num, cur.Address, a.Point)
		} else {
			err = s.store.SaveManual(ctx, store.Manual{AddrKey: cur.AddrKey, Addr: cur.Address, Recipient: cur.Recipient,
				Lat: a.Point.Lat, Lon: a.Point.Lon, Src: station.SrcDriver})
		}
		if err != nil {
			return View{}, err
		}
		cur.State, cur.Lat, cur.Lon = store.Resolved, a.Point.Lat, a.Point.Lon
	}
	if err := s.store.UpdatePoint(ctx, jobID, *cur); err != nil {
		return View{}, err
	}
	if err := s.advance(ctx, jobID); err != nil {
		return View{}, err
	}
	return s.present(ctx, jobID)
}

func firstPending(pts []store.Point) *store.Point {
	for i := range pts {
		if pts[i].State == store.Pending {
			return &pts[i]
		}
	}
	return nil
}

// present — View задания. Для вопроса нужна ссылка поиска от all-maps: если all-maps
// недоступен, задание завершается ошибкой (SPEC.md, раздел 6).
func (s *Service) present(ctx context.Context, id int64) (View, error) {
	j, pts, err := s.store.Job(ctx, id)
	if err != nil {
		return View{}, err
	}
	if j == nil {
		return View{}, fmt.Errorf("задание %d не найдено", id)
	}
	v := View{JobID: j.ID, Owner: j.Owner, Status: j.Status, Error: j.Error}
	switch j.Status {
	case store.NeedsInput:
		cur := firstPending(pts)
		if cur == nil {
			return View{}, fmt.Errorf("задание %d ждёт ответа, но вопросов нет", id)
		}
		q := &Question{JobID: j.ID, Seq: cur.Seq, Recipient: cur.Recipient, Address: cur.Address, Phone: cur.Phone, Comment: cur.Comment, Reason: cur.Reason}
		for _, p := range pts {
			if p.Reason != "" {
				q.Total++
				if p.State != store.Pending {
					q.Index++
				}
			}
		}
		q.Index++
		if q.SearchURL, err = s.maps.SearchLink(ctx, cur.Address); err != nil {
			msg := "all-maps не дал ссылку поиска: " + err.Error()
			if err := s.store.SetStatus(ctx, id, store.Failed, msg); err != nil {
				return View{}, err
			}
			v.Status, v.Error = store.Failed, msg
			return v, nil
		}
		v.Question = q
	case store.Done:
		var r report.Route
		if err := json.Unmarshal([]byte(j.Result), &r); err != nil {
			return View{}, fmt.Errorf("результат задания %d: %w", id, err)
		}
		pdf, err := report.PDF(r)
		if err != nil {
			return View{}, fmt.Errorf("PDF задания %d: %w", id, err)
		}
		date := ""
		if len(r.Invoices) > 0 {
			date = " " + r.Invoices[0].Date
		}
		v.Output = &Output{Summary: r.Summary(), FileName: "Маршрут" + date + ".pdf", PDF: pdf, Loading: report.Loading(r), Links: report.Links(r)}
	}
	return v, nil
}

var errReask = errors.New("all-maps указал на точки — переспросить водителя")
