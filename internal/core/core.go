// Package core runs jobs: invoice → point coordinates → route → outputs (SPEC.md, section 6).
// The core knows nothing about the user interface: adapters call Create, Answer, Pending
// and receive notifications through Subscribe.
package core

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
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

// MaxStops is how many points the all-maps optimization accepts.
const MaxStops = 30

// MaxDepotDistance: driver coordinates farther from the depot are rejected.
const MaxDepotDistance = 1000_000.0

type Config struct {
	Depot        geo.Point
	TruckT       float64
	PollInterval time.Duration // all-maps task polling
}

// Source is a fresh station list of a brand (internal/brands).
type Source func(ctx context.Context) ([]station.Station, error)

type Service struct {
	cfg     Config
	store   *store.Store
	maps    maps.Maps
	regions *station.Regions
	sources map[string]Source

	mu   sync.Mutex // job state transitions
	wake chan struct{}

	subsMu sync.Mutex
	subs   []func(View)
}

func New(cfg Config, st *store.Store, m maps.Maps, regions *station.Regions, sources map[string]Source) *Service {
	return &Service{cfg: cfg, store: st, maps: m, regions: regions, sources: sources, wake: make(chan struct{}, 1)}
}

// View is the job state shown to an adapter.
type View struct {
	JobID    int64 // 0: no job was created (the document did not parse)
	Owner    string
	Status   string // store.NeedsInput | Running | Done | Failed
	Question *Question
	Output   *Output
	Error    string
	CachedAt time.Time // non-zero: the result comes from the cache, the invoice was computed before
}

// Question is an unresolved point whose coordinates are needed from the driver.
type Question struct {
	JobID                              int64
	Seq                                int
	Recipient, Address, Phone, Comment string
	Reason                             string // why the point was not found; kept in the job for diagnostics
	SearchURL                          string
}

// Output holds the three job outputs (SPEC.md, section 5).
type Output struct {
	Summary  string
	FileName string
	PDF      []byte
	Loading  string
	Links    string
}

// InputError means the driver's answer was rejected; the adapter shows the reason and repeats the question.
type InputError struct{ Msg string }

func (e *InputError) Error() string { return e.Msg }

// Answer is either point coordinates or a skip.
type Answer struct {
	Skip  bool
	Point geo.Point
}

// ParseAnswer accepts "55.123456, 37.123456" or "пропустить" (skip).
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

// header is the invoice header stored in a job.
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

// Create starts a new job from an invoice PDF.
func (s *Service) Create(ctx context.Context, owner string, pdf []byte) (View, error) {
	doc, err := invoice.Parse(pdf)
	if err != nil {
		return View{Owner: owner, Status: store.Failed, Error: "Это не похоже на «Накладную на перевозку» 1С: " + err.Error()}, nil
	}
	return s.create(ctx, owner, doc)
}

func (s *Service) create(ctx context.Context, owner string, doc *invoice.Document) (View, error) {
	pts := doc.Points()
	if len(pts) == 0 {
		return View{Owner: owner, Status: store.Failed, Error: "В накладной нет ни одной точки с адресом."}, nil
	}
	ids := make([]station.ID, len(pts))
	for i, p := range pts {
		var err error
		if ids[i], err = pointStation(p); err != nil {
			return View{Owner: owner, Status: store.Failed, Error: "Накладная: " + err.Error()}, nil
		}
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
	jps, err := s.resolve(ctx, pts, ids)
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

// key is the cache key: invoice content, depot and truck (SPEC.md, section 6).
func (s *Service) key(doc *invoice.Document) string {
	sum := sha256.Sum256(fmt.Appendf(nil, "%s|%s|%g", doc.Fingerprint(), s.cfg.Depot, s.cfg.TruckT))
	return hex.EncodeToString(sum[:])
}

// pointStation identifies the point station by its recipients (SPEC.md, 3.1): names without a brand
// are skipped, names of different stations are an error. A zero ID means a point without a brand.
func pointStation(p invoice.Point) (station.ID, error) {
	var (
		id   station.ID
		from invoice.Recipient
	)
	for _, r := range p.Recipients {
		cur, ok := station.Identify(r.Name)
		switch {
		case !ok:
		case id == (station.ID{}):
			id, from = cur, r
		case cur != id:
			return station.ID{}, fmt.Errorf("у адреса «%s» получатели разных станций: «%s» (%s) и «%s» (%s)",
				p.Address, from.Name, invoice.Refs(from.Rows), r.Name, invoice.Refs(r.Rows))
		}
	}
	return id, nil
}

// resolve finds point coordinates: database → fresh brand list → ask the driver (SPEC.md, 3.4).
// ids are the point stations from pointStation.
func (s *Service) resolve(ctx context.Context, pts []invoice.Point, ids []station.ID) ([]store.Point, error) {
	refreshed := map[string]error{} // brand → refresh error; a present key means already refreshed
	out := make([]store.Point, len(pts))
	for i, p := range pts {
		jp := store.Point{Seq: i + 1, Recipient: p.Recipient(), Address: p.Address, Phone: p.Phone, Comment: p.Comment, State: store.Pending}
		if id := ids[i]; id == (station.ID{}) {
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
		} else {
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
		}
		if jp.State == store.Pending {
			if err := s.geocode(ctx, &jp); err != nil {
				return nil, err
			}
		}
		if jp.State == store.Pending {
			if err := s.suggest(ctx, &jp); err != nil {
				return nil, err
			}
		}
		out[i] = jp
	}
	return out, nil
}

// geocode looks a point up by its address (SPEC.md, 3.4). The answer is accepted only if the geocoder
// matched exactly one house within MaxDepotDistance; it is saved like a driver answer. Otherwise the
// reason is appended and the driver is asked; a geocoder failure is such a reason too, like a brand list failure.
func (s *Service) geocode(ctx context.Context, p *store.Point) error {
	places, err := s.maps.Geocode(ctx, p.Address)
	if err != nil {
		slog.Warn("геокодер не ответил", "address", p.Address, "err", err)
		p.Reason += " Геокодер не ответил: " + err.Error() + "."
		return nil
	}
	var exact []geo.Point
	for _, pl := range places {
		if pl.Exact {
			exact = append(exact, pl.Point)
		}
	}
	switch {
	case len(exact) == 0:
		p.Reason += " Геокодер не нашёл дом."
	case len(exact) > 1:
		p.Reason += fmt.Sprintf(" Геокодер нашёл домов: %d.", len(exact))
	default:
		return s.accept(ctx, p, exact[0], "Геокодер нашёл дом")
	}
	return nil
}

// fuelTag is the Yandex tag of fuel stations. The points are fuel stations, and the filter drops
// what else the text brings up, such as the post office of the postcode in the address.
const fuelTag = "gasstation"

// suggest looks a point up as an organization by recipient and address, as the Yandex Maps search
// does (SPEC.md, 3.4): the answer is accepted only if Yandex suggests exactly one fuel station within
// MaxDepotDistance. Otherwise the reason is appended and the driver is asked; a failure is such a reason too.
func (s *Service) suggest(ctx context.Context, p *store.Point) error {
	orgs, err := s.maps.Orgs(ctx, searchText(*p))
	if err != nil {
		slog.Warn("поиск организаций не ответил", "text", searchText(*p), "err", err)
		p.Reason += " Поиск организаций не ответил: " + err.Error() + "."
		return nil
	}
	var fuel []maps.Org
	for _, o := range orgs {
		if slices.Contains(o.Tags, fuelTag) {
			fuel = append(fuel, o)
		}
	}
	switch len(fuel) {
	case 0:
		p.Reason += " Поиск организаций не нашёл АЗС."
		return nil
	case 1:
	default:
		p.Reason += fmt.Sprintf(" Поиск организаций нашёл АЗС: %d.", len(fuel))
		return nil
	}
	pt, err := s.maps.Locate(ctx, fuel[0].URI)
	if err != nil {
		slog.Warn("координаты организации не получены", "uri", fuel[0].URI, "err", err)
		p.Reason += " Поиск организаций не ответил: " + err.Error() + "."
		return nil
	}
	return s.accept(ctx, p, pt, "Поиск организаций нашёл АЗС")
}

// accept takes a point Yandex found for p unless it is farther than MaxDepotDistance from the depot,
// then the reason says what was found and how far. The point is saved like a driver answer, with the
// geocoder as its source: the coordinates come from the Yandex geocoder in both searches.
func (s *Service) accept(ctx context.Context, p *store.Point, pt geo.Point, found string) error {
	if d := geo.Distance(s.cfg.Depot, pt); d > MaxDepotDistance {
		p.Reason += fmt.Sprintf(" %s в %.0f км от депо.", found, d/1000)
		return nil
	}
	if err := s.save(ctx, *p, pt, station.SrcGeocoder); err != nil {
		return err
	}
	p.State, p.Lat, p.Lon, p.Reason = store.Resolved, pt.Lat, pt.Lon, ""
	return nil
}

// searchText is what Yandex is searched for: recipient and address, as if both lines were typed
// into the Yandex Maps search; the address alone often finds only a district.
func searchText(p store.Point) string { return p.Recipient + " " + p.Address }

// save stores point coordinates from the driver or the geocoder (src) where the next lookup finds
// them: a branded point as a station, an unbranded one as a manual point (SPEC.md, 3.5).
func (s *Service) save(ctx context.Context, p store.Point, pt geo.Point, src string) error {
	if p.Brand != "" {
		return s.store.SaveStation(ctx, src, p.Brand, p.Region, p.Num, p.Address, pt)
	}
	return s.store.SaveManual(ctx, store.Manual{AddrKey: p.AddrKey, Addr: p.Address, Recipient: p.Recipient,
		Lat: pt.Lat, Lon: pt.Lon, Src: src})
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

// advance runs after points change: unresolved points wait for answers, otherwise the route is built.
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

// Pending returns the owner's job waiting for an answer, or nil.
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

// Answer applies the driver's answer to the question about point seq of job jobID.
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
		if err := s.save(ctx, *cur, a.Point, station.SrcDriver); err != nil {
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

// present builds the job View. A question needs a search link from all-maps; if all-maps
// is unavailable, the job fails (SPEC.md, section 6).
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
		if q.SearchURL, err = s.maps.SearchLink(ctx, searchText(*cur)); err != nil {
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
