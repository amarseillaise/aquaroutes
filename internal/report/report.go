// Package report builds the job outputs: route PDF, loading message, links (SPEC.md, section 5).
// All are pure functions of Route, so a cached result renders exactly like a fresh one.
package report

import (
	"fmt"
	"math"
	"strings"
)

type Invoice struct{ No, Date string }

// Stop is a route point; distance and time are from the previous point (from the depot for the first one).
type Stop struct {
	N                                  int
	Recipient, Address, Phone, Comment string
	DistanceM, DurationS               int
}

// Link is a link to a part of the route; From/To are indexes in the list "depot, points 1…n, depot".
type Link struct {
	URL      string
	From, To int
}

type Route struct {
	Invoices             []Invoice
	Driver               string
	Stops                []Stop
	ReturnM, ReturnS     int // last point → depot
	DistanceM, DurationS int
	Links                []Link
	Skipped              []Stop // off-route points ("Вне маршрута")
	Attribution          string
}

// Title renders "Накладные № 1, 2 от 04.11.2026".
func (r Route) Title() string {
	byDate := map[string][]string{}
	var dates []string
	for _, inv := range r.Invoices {
		if _, ok := byDate[inv.Date]; !ok {
			dates = append(dates, inv.Date)
		}
		byDate[inv.Date] = append(byDate[inv.Date], inv.No)
	}
	parts := make([]string, len(dates))
	for i, d := range dates {
		parts[i] = fmt.Sprintf("№ %s от %s", strings.Join(byDate[d], ", "), d)
	}
	word := "Накладная"
	if len(r.Invoices) > 1 {
		word = "Накладные"
	}
	return word + " " + strings.Join(parts, "; ")
}

// Summary is one line: invoices, points, km, time.
func (r Route) Summary() string {
	s := fmt.Sprintf("%s: %s, %s, %s", r.Title(), points(len(r.Stops)), Km(r.DistanceM), Duration(r.DurationS))
	if len(r.Skipped) > 0 {
		s += fmt.Sprintf("; вне маршрута — %d", len(r.Skipped))
	}
	return s
}

func points(n int) string {
	switch {
	case n%10 == 1 && n%100 != 11:
		return fmt.Sprintf("%d точка", n)
	case n%10 >= 2 && n%10 <= 4 && (n%100 < 12 || n%100 > 14):
		return fmt.Sprintf("%d точки", n)
	}
	return fmt.Sprintf("%d точек", n)
}

// Km renders "95,2 км" below 100 km, whole kilometers above.
func Km(m int) string {
	km := float64(m) / 1000
	if km < 100 {
		return strings.Replace(fmt.Sprintf("%.1f км", km), ".", ",", 1)
	}
	return fmt.Sprintf("%.0f км", km)
}

// Duration renders "1 ч 05 мин" or "12 мин".
func Duration(s int) string {
	min := int(math.Round(float64(s) / 60))
	if min < 60 {
		return fmt.Sprintf("%d мин", min)
	}
	return fmt.Sprintf("%d ч %02d мин", min/60, min%60)
}

func (r Route) label(i int) string {
	if i == 0 || i == len(r.Stops)+1 {
		return "депо"
	}
	return fmt.Sprintf("точка %d", i)
}

// LinkLabel renders "депо → точка 19".
func (r Route) LinkLabel(l Link) string { return r.label(l.From) + " → " + r.label(l.To) }

// Loading is the loading order message: the reverse of the delivery order, the last point is loaded first.
// Points are numbered in loading order and separated by blank lines.
func Loading(r Route) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Погрузка — %s. Первой грузится последняя точка маршрута:\n", r.Title())
	for i := range r.Stops {
		s := r.Stops[len(r.Stops)-1-i]
		fmt.Fprintf(&b, "\n%d. %s — %s\n", i+1, s.Recipient, s.Address)
	}
	if len(r.Skipped) > 0 {
		b.WriteString("\nВне маршрута:\n")
		for _, s := range r.Skipped {
			fmt.Fprintf(&b, "\n• %s — %s\n", s.Recipient, s.Address)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// Links lists the Yandex Maps route links and a short tip about the truck mode.
func Links(r Route) string {
	var b strings.Builder
	if len(r.Links) == 1 {
		b.WriteString("Маршрут в Яндекс.Картах:\n" + r.Links[0].URL + "\n")
	} else {
		fmt.Fprintf(&b, "Маршрут в Яндекс.Картах, %d части — открывайте по очереди:\n", len(r.Links))
		for i, l := range r.Links {
			fmt.Fprintf(&b, "\n%d) %s\n%s\n", i+1, r.LinkLabel(l), l.URL)
		}
	}
	b.WriteString("\nСовет: в Яндекс.Картах можно включить грузовой режим.")
	return b.String()
}
