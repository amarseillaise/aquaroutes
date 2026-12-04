// Package invoice parses the 1C print form "Накладная на перевозку" (transport invoice; SPEC.md, section 2).
package invoice

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/ledongthuc/pdf"
)

// Document is one PDF: one or more invoices of a single trip.
type Document struct {
	Driver   string
	Invoices []Invoice
}

type Invoice struct {
	No, Date               string // «179990», «04.11.2026»
	Rows                   []Row
	TotalPlaces, TotalMass float64 // totals row ("ИТОГО")
}

// Row is a table row, one "Расход" (shipment).
type Row struct {
	N                                  int
	Recipient, Address, Phone, Comment string
	Places, Mass                       float64
}

// Table column titles from left to right, without spaces.
var header = [nCols]string{"№п/п", "Накладная", "Получатель", "Адресдоставки", "Телефон",
	"Суммузабрать", "Комментарий", "Количествомест", "Массагруза", "Торг.представитель"}

const (
	cN = iota
	cRashod
	cRecipient
	cAddress
	cPhone
	cSum
	cComment
	cPlaces
	cMass
	cRep
	nCols
)

var (
	reTitle  = regexp.MustCompile(`^Накладная на перевозку № (\d+) от (\d\d\.\d\d\.\d{4}) г\.$`)
	reDriver = regexp.MustCompile(`^Водитель : (.+)$`)
	reRashod = regexp.MustCompile(`^Расход № \d+ от \d\d\.\d\d\.\d{4} г\.$`)
	reSpace  = regexp.MustCompile(`\s+`)
	reEmpty  = regexp.MustCompile(`(\s*\(\s*\))+$`) // empty parentheses 1C appends to addresses: "…, АЗС ()"
)

// Parse parses a PDF. A document of another form is an error naming the page and the reason.
func Parse(data []byte) (*Document, error) {
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, fmt.Errorf("не PDF: %w", err)
	}
	pages := make([][]Cell, r.NumPage())
	for i := range pages {
		if pages[i], err = extractPage(r.Page(i + 1)); err != nil {
			return nil, fmt.Errorf("стр. %d: %w", i+1, err)
		}
	}
	return parseCells(pages)
}

// parseCells parses page cells; a pure function.
func parseCells(pages [][]Cell) (*Document, error) {
	var (
		doc  Document
		cur  *Invoice
		open bool // the current invoice is not yet closed by its totals row
		grid []Rect
	)
	for p, cells := range pages {
		fail := func(format string, a ...any) (*Document, error) {
			return nil, fmt.Errorf("стр. %d: "+format, append([]any{p + 1}, a...)...)
		}
		for _, l := range lines(cells) {
			first := l[0].text()
			switch {
			case reTitle.MatchString(first):
				if open {
					return fail("накладная %s не закрыта строкой ИТОГО", cur.No)
				}
				m := reTitle.FindStringSubmatch(first)
				if _, err := time.Parse("02.01.2006", m[2]); err != nil {
					return fail("накладная %s: нет такой даты «%s»", m[1], m[2])
				}
				doc.Invoices = append(doc.Invoices, Invoice{No: m[1], Date: m[2]})
				cur, open = &doc.Invoices[len(doc.Invoices)-1], true

			case reDriver.MatchString(first):
				d := reDriver.FindStringSubmatch(first)[1]
				if doc.Driver != "" && doc.Driver != d {
					return fail("в накладных разные водители: «%s» и «%s»", doc.Driver, d)
				}
				doc.Driver = d

			case isHeader(l):
				if grid != nil && !onGrid(l, grid) {
					return fail("колонки таблицы не совпадают с первой страницей")
				}
				grid = make([]Rect, nCols)
				for i, c := range l {
					grid[i] = c.Clip
				}

			case grid != nil && onGrid(l, grid):
				if !open {
					return fail("строка таблицы вне накладной")
				}
				row, err := parseRow(l, len(cur.Rows)+1)
				if err != nil {
					return fail("накладная %s, %v", cur.No, err)
				}
				cur.Rows = append(cur.Rows, row)

			case first == "ИТОГО :":
				if !open || grid == nil {
					return fail("ИТОГО вне накладной")
				}
				pc, ok1 := cellAt(l, grid[cPlaces])
				mc, ok2 := cellAt(l, grid[cMass])
				if !ok1 || !ok2 {
					return fail("накладная %s: в ИТОГО нет мест или массы", cur.No)
				}
				var err1, err2 error
				cur.TotalPlaces, err1 = number(pc.text())
				cur.TotalMass, err2 = number(mc.text())
				if err1 != nil || err2 != nil {
					return fail("накладная %s: ИТОГО мест «%s», массы «%s»", cur.No, pc.text(), mc.text())
				}
				open = false
			}
		}
	}
	switch {
	case len(doc.Invoices) == 0:
		return nil, errors.New("не найдено ни одной «Накладной на перевозку»")
	case open:
		return nil, fmt.Errorf("накладная %s не закрыта строкой ИТОГО", cur.No)
	case doc.Driver == "":
		return nil, errors.New("не найден водитель")
	}
	for _, inv := range doc.Invoices {
		if err := inv.reconcile(); err != nil {
			return nil, err
		}
	}
	return &doc, nil
}

func parseRow(l []Cell, want int) (Row, error) {
	var t [nCols]string
	for i, c := range l {
		t[i] = c.text()
	}
	n, err := strconv.Atoi(t[cN])
	if err != nil || n != want {
		return Row{}, fmt.Errorf("№ п/п «%s», ожидался %d", t[cN], want)
	}
	if !reRashod.MatchString(t[cRashod]) {
		return Row{}, fmt.Errorf("№ п/п %d: в колонке «Накладная» «%s»", n, t[cRashod])
	}
	places, err1 := number(t[cPlaces])
	mass, err2 := number(t[cMass])
	if err1 != nil || err2 != nil {
		return Row{}, fmt.Errorf("№ п/п %d: мест «%s», масса «%s»", n, t[cPlaces], t[cMass])
	}
	return Row{n, t[cRecipient], t[cAddress], t[cPhone], t[cComment], places, mass}, nil
}

// reconcile checks the rows against the totals row: if cells were assigned to the wrong rows,
// the sums diverge. Places are integers and must match exactly; masses have three decimals
// in rows and two in the totals.
func (inv Invoice) reconcile() error {
	if len(inv.Rows) == 0 {
		return fmt.Errorf("накладная %s: нет строк", inv.No)
	}
	var places, mass float64
	for _, r := range inv.Rows {
		places += r.Places
		mass += r.Mass
	}
	if places != inv.TotalPlaces || math.Abs(mass-inv.TotalMass) > 0.005+0.0005*float64(len(inv.Rows))+1e-9 {
		return fmt.Errorf("накладная %s: по строкам мест %g, массы %.3f, а в ИТОГО %g и %.2f",
			inv.No, places, mass, inv.TotalPlaces, inv.TotalMass)
	}
	return nil
}

const eps = 0.05 // pt: coordinates in the stream have two decimals

func near(a, b float64) bool { return math.Abs(a-b) < eps }

// text is the cell text: lines from top to bottom, joined without a separator
// (when 1C wraps at a space it keeps the space at the end of the line, when it wraps
// inside a word there is none), whitespace collapsed, empty parentheses at the end removed:
// with them Yandex Maps does not find an address unambiguously.
func (c Cell) text() string {
	runs := append([]Run(nil), c.Runs...)
	sort.SliceStable(runs, func(i, j int) bool {
		if !near(runs[i].Y, runs[j].Y) {
			return runs[i].Y > runs[j].Y
		}
		return runs[i].X < runs[j].X
	})
	var b strings.Builder
	for _, r := range runs {
		b.WriteString(r.S)
	}
	return reEmpty.ReplaceAllString(strings.TrimSpace(reSpace.ReplaceAllString(b.String(), " ")), "")
}

// number — «1 288,002» → 1288.002.
func number(s string) (float64, error) {
	f, err := strconv.ParseFloat(strings.NewReplacer(" ", "", "\u00a0", "", ",", ".").Replace(s), 64)
	if err == nil && (math.IsNaN(f) || math.IsInf(f, 0)) {
		return 0, fmt.Errorf("не число: «%s»", s)
	}
	return f, err
}

// lines groups cells with equal Y: top to bottom, left to right within a line.
func lines(cells []Cell) [][]Cell {
	type key struct{ y0, y1 int64 }
	idx := map[key]int{}
	var out [][]Cell
	for _, c := range cells {
		k := key{int64(math.Round(c.Clip.Y0 * 100)), int64(math.Round(c.Clip.Y1 * 100))}
		i, ok := idx[k]
		if !ok {
			i = len(out)
			idx[k] = i
			out = append(out, nil)
		}
		out[i] = append(out[i], c)
	}
	for _, l := range out {
		sort.Slice(l, func(i, j int) bool { return l[i].Clip.X0 < l[j].Clip.X0 })
	}
	sort.Slice(out, func(i, j int) bool { return out[i][0].Clip.Y1 > out[j][0].Clip.Y1 })
	return out
}

func onGrid(l []Cell, grid []Rect) bool {
	if len(l) != len(grid) {
		return false
	}
	for i := range l {
		if !near(l[i].Clip.X0, grid[i].X0) || !near(l[i].Clip.X1, grid[i].X1) {
			return false
		}
	}
	return true
}

func isHeader(l []Cell) bool {
	if len(l) != nCols {
		return false
	}
	for i, c := range l {
		if strings.ReplaceAll(c.text(), " ", "") != header[i] {
			return false
		}
	}
	return true
}

// cellAt returns the cell of a line that starts at the column's X.
func cellAt(l []Cell, col Rect) (Cell, bool) {
	for _, c := range l {
		if near(c.Clip.X0, col.X0) {
			return c, true
		}
	}
	return Cell{}, false
}
