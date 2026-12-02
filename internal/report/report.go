// Package report — выходы задания: PDF маршрута, сообщение о погрузке, ссылки (SPEC.md, раздел 5).
// Всё — чистые функции от Route, поэтому результат из кэша рисуется так же, как свежий.
package report

import (
	"fmt"
	"math"
	"strings"
)

type Invoice struct{ No, Date string }

// Stop — точка маршрута; расстояние и время — от предыдущей точки (для первой — от депо).
type Stop struct {
	N                                  int
	Recipient, Address, Phone, Comment string
	DistanceM, DurationS               int
}

// Link — ссылка на часть маршрута; From/To — индексы в списке «депо, точки 1…n, депо».
type Link struct {
	URL      string
	From, To int
}

type Route struct {
	Invoices             []Invoice
	Driver               string
	Stops                []Stop
	ReturnM, ReturnS     int // последняя точка → депо
	DistanceM, DurationS int
	Links                []Link
	Skipped              []Stop // «Вне маршрута»
	Attribution          string
}

// Title — «Накладные № 1, 2 от 04.11.2026».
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

// Summary — одна строка: накладные, точки, км, время.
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

// Km — «95,2 км» до 100 км, дальше — целые.
func Km(m int) string {
	km := float64(m) / 1000
	if km < 100 {
		return strings.Replace(fmt.Sprintf("%.1f км", km), ".", ",", 1)
	}
	return fmt.Sprintf("%.0f км", km)
}

// Duration — «1 ч 05 мин», «12 мин».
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

// LinkLabel — «депо → точка 19».
func (r Route) LinkLabel(l Link) string { return r.label(l.From) + " → " + r.label(l.To) }

// Loading — сообщение о порядке погрузки: обратный порядку выгрузки, первой грузится последняя точка.
func Loading(r Route) string {
	var b strings.Builder
	fmt.Fprintf(&b, "Погрузка — %s. Первой грузится последняя точка маршрута:\n", r.Title())
	for i := len(r.Stops) - 1; i >= 0; i-- {
		s := r.Stops[i]
		fmt.Fprintf(&b, "%d. %s — %s\n", s.N, s.Recipient, s.Address)
	}
	if len(r.Skipped) > 0 {
		b.WriteString("\nВне маршрута:\n")
		for _, s := range r.Skipped {
			fmt.Fprintf(&b, "• %s — %s\n", s.Recipient, s.Address)
		}
	}
	return strings.TrimRight(b.String(), "\n")
}

// Links — ссылки на маршрут в Яндекс.Картах и короткий совет про грузовой режим.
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
