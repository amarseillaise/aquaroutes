package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"aquaroutes/internal/geo"
	"aquaroutes/internal/maps"
	"aquaroutes/internal/report"
	"aquaroutes/internal/station"
	"aquaroutes/internal/store"
)

// Run is the background worker: running jobs one at a time, in order. Unfinished jobs are
// picked up from the database after a restart, including polling an already started all-maps task.
func (s *Service) Run(ctx context.Context) error {
	for {
		j, err := s.store.NextRunning(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return fmt.Errorf("очередь заданий: %w", err)
		}
		if j == nil {
			select {
			case <-ctx.Done():
				return nil
			case <-s.wake:
			case <-time.After(time.Minute):
			}
			continue
		}
		if err := s.process(ctx, j); err != nil {
			if ctx.Err() != nil {
				return nil // shutdown: the job stays running and continues after a restart
			}
			return err
		}
	}
}

// process builds the job route and notifies subscribers of the result.
func (s *Service) process(ctx context.Context, j *store.Job) error {
	err := s.route(ctx, j)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	var serr error
	switch {
	case err == nil:
	case errors.Is(err, errReask):
		serr = s.advance(ctx, j.ID)
	default:
		slog.Warn("задание не выполнено", "job", j.ID, "err", err)
		serr = s.store.SetStatus(ctx, j.ID, store.Failed, err.Error())
	}
	var v View
	if serr == nil {
		v, serr = s.present(ctx, j.ID)
	}
	s.mu.Unlock()
	if serr != nil {
		return serr
	}
	s.notify(v)
	return nil
}

func stopID(seq int) string { return "p" + strconv.Itoa(seq) }

// route runs the all-maps task: start, polling, links, result. An error is the reason shown to the driver.
func (s *Service) route(ctx context.Context, j *store.Job) error {
	_, pts, err := s.store.Job(ctx, j.ID)
	if err != nil {
		return err
	}
	bySeq := map[string]store.Point{}
	var stops []maps.Stop
	for _, p := range pts {
		if p.State == store.Resolved {
			stops = append(stops, maps.Stop{ID: stopID(p.Seq), Point: geo.Point{Lat: p.Lat, Lon: p.Lon}})
			bySeq[stopID(p.Seq)] = p
		}
	}
	taskID := j.TaskID
	for {
		if taskID == "" {
			if taskID, err = s.maps.StartOptimize(ctx, s.cfg.Depot, stops, s.cfg.TruckT); err != nil {
				return fmt.Errorf("all-maps не принял расчёт маршрута: %w", err)
			}
			if err := s.store.SetTask(ctx, j.ID, taskID); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(s.cfg.PollInterval):
		}
		st, err := s.maps.Task(ctx, taskID)
		switch {
		case errors.Is(err, maps.ErrTaskNotFound):
			// all-maps lost the task (restart): the calculation is deterministic, so send it again.
			slog.Info("задача all-maps потеряна, отправляю заново", "job", j.ID, "task", taskID)
			taskID = ""
			if err := s.store.SetTask(ctx, j.ID, ""); err != nil {
				return err
			}
			continue
		case err != nil:
			return fmt.Errorf("all-maps недоступен: %w", err)
		case st.Failed != nil:
			return s.failure(ctx, j.ID, st.Failed, bySeq)
		case st.Route == nil:
			continue
		}
		return s.finish(ctx, j, st.Route, pts, bySeq)
	}
}

// failure: an error on specific points sends them back to the driver to check coordinates;
// otherwise the job fails.
func (s *Service) failure(ctx context.Context, jobID int64, f *maps.Failure, bySeq map[string]store.Point) error {
	msg := fmt.Sprintf("all-maps не построил маршрут (%s): %s", f.Code, f.Message)
	if f.Hint != "" {
		msg += " " + f.Hint
	}
	if len(f.PointIDs) == 0 {
		return errors.New(msg)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range f.PointIDs {
		p, ok := bySeq[id]
		if !ok {
			return fmt.Errorf("%s; неизвестная точка «%s»", msg, id)
		}
		p.State, p.Reason = store.Pending, msg+" Проверьте координаты точки."
		if err := s.store.UpdatePoint(ctx, jobID, p); err != nil {
			return err
		}
	}
	if err := s.store.SetTask(ctx, jobID, ""); err != nil {
		return err
	}
	return errReask
}

func (s *Service) finish(ctx context.Context, j *store.Job, rt *maps.Route, pts []store.Point, bySeq map[string]store.Point) error {
	if len(rt.Order) != len(bySeq) || len(rt.Legs) != len(rt.Order)+1 {
		return fmt.Errorf("all-maps вернул неполный маршрут: точек %d из %d, отрезков %d", len(rt.Order), len(bySeq), len(rt.Legs))
	}
	var h header
	if err := json.Unmarshal([]byte(j.Doc), &h); err != nil {
		return fmt.Errorf("шапка задания: %w", err)
	}
	r := report.Route{Invoices: h.Invoices, Driver: h.Driver, DistanceM: rt.DistanceM, DurationS: rt.DurationS, Attribution: rt.Attribution}
	line := []geo.Point{s.cfg.Depot}
	seen := map[string]bool{}
	for i, id := range rt.Order {
		p, ok := bySeq[id]
		if !ok || seen[id] {
			return fmt.Errorf("all-maps вернул в порядке неизвестную или повторную точку «%s»", id)
		}
		seen[id] = true
		leg := rt.Legs[i]
		r.Stops = append(r.Stops, report.Stop{N: i + 1, Name: stopName(p), Recipient: p.Recipient, Address: p.Address, Phone: p.Phone,
			Comment: p.Comment, DistanceM: leg.DistanceM, DurationS: leg.DurationS})
		line = append(line, geo.Point{Lat: p.Lat, Lon: p.Lon})
	}
	last := rt.Legs[len(rt.Legs)-1]
	r.ReturnM, r.ReturnS = last.DistanceM, last.DurationS
	line = append(line, s.cfg.Depot)
	for _, p := range pts {
		if p.State == store.Skipped {
			r.Skipped = append(r.Skipped, report.Stop{Name: stopName(p), Recipient: p.Recipient, Address: p.Address, Phone: p.Phone, Comment: p.Comment})
		}
	}
	links, err := s.maps.RouteLinks(ctx, line)
	if err != nil {
		return fmt.Errorf("all-maps не дал ссылки на маршрут: %w", err)
	}
	for _, l := range links {
		r.Links = append(r.Links, report.Link{URL: l.URL, From: l.From, To: l.To})
	}
	if _, err := report.PDF(r); err != nil { // make sure the outputs render before reporting "done"
		return fmt.Errorf("PDF маршрута: %w", err)
	}
	rb, err := json.Marshal(r)
	if err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store.Finish(ctx, j.ID, string(rb))
}

// stopName is the point name for the warehouse: the station label if the brand is known,
// otherwise the recipient from the invoice.
func stopName(p store.Point) string {
	if p.Brand == "" {
		return p.Recipient
	}
	return station.Label(station.ID{Brand: p.Brand, Num: p.Num})
}
