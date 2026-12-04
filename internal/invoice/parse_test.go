package invoice

import (
	"reflect"
	"strings"
	"testing"
)

// Columns of the 1C form (X of cell clipping areas), as in real invoices.
var cols = [nCols][2]float64{{28.32, 52.56}, {52.56, 149.52}, {149.52, 253.08}, {253.08, 438.96},
	{438.96, 515.52}, {515.52, 569.16}, {569.16, 636.72}, {636.72, 684.48}, {684.48, 748.08}, {748.08, 815.64}}

// cell builds a cell; every text line is a separate run from top to bottom.
func cell(x0, y0, x1, y1 float64, text string) Cell {
	c := Cell{Clip: Rect{x0, y0, x1, y1}}
	if text != "" {
		for i, s := range strings.Split(text, "\n") {
			c.Runs = append(c.Runs, Run{x0 + 1.5, y1 - 8 - 8*float64(i), s})
		}
	}
	return c
}

// tableRow is a 26 pt high table row with its top at y; "\n" in the text wraps inside a cell.
func tableRow(y float64, texts ...string) []Cell {
	l := make([]Cell, nCols)
	for i := range l {
		l[i] = cell(cols[i][0], y-26, cols[i][1], y, texts[i])
	}
	return l
}

type fixture struct {
	n3, recipient3, totalPlaces, date string // date: of the invoice, 04.11.2026 if empty
	noTotal, noDriver                 bool
}

// pages is an invoice on two pages: header, table header, 2 rows; the second page has row 3 and the totals.
func (f fixture) pages() [][]Cell {
	gpn, addr := "Газпромнефть-центр=372(ДО\nСТ. ПОН.,ПЯТНИЦА)", "Московская обл, Трасса М-11, \n75 км ( справа), АЗС ()"
	date := "04.11.2026"
	if f.date != "" {
		date = f.date
	}
	p1 := []Cell{
		cell(28.32, 551.88, 515.40, 567, "Накладная на перевозку № 100 от "+date+" г."),
		cell(569.16, 551.88, 815.64, 567, "ПРОБЕГ"),
	}
	if !f.noDriver {
		p1 = append(p1, cell(28.32, 514.68, 815.64, 524.76, "Водитель : Иванов И. И."))
	}
	p1 = append(p1, tableRow(508, "№\nп/п", "Накладная", "Получатель", "Адрес доставки", "Телефон",
		"Сумму \nзабрать", "Комментарий", "Количество\nмест", "Масса груза", "Торг. \nпредставитель")...)
	p1 = append(p1, tableRow(482, "1", "Расход № 11 от 02.11.2026 г.", "Водители незамерзайка", "", "", "", "", "4", "20,4", "")...)
	p1 = append(p1, tableRow(456, "2", "Расход № 12 от 02.11.2026 г.", gpn, addr, "8-900-000-00-01", "", "", "1 000", "1 288,002", "Петров")...)

	recipient3 := gpn
	if f.recipient3 != "" {
		recipient3 = f.recipient3
	}
	p2 := tableRow(566, f.n3, "Расход № 13 от 03.11.2026 г.", recipient3, addr, "Ирина", "", "после 9:00", "20", "3,1", "Петров")
	if !f.noTotal {
		p2 = append(p2,
			cell(28.32, 530, 515.52, 540, "ИТОГО :"), cell(515.52, 530, 569.16, 540, ""), cell(569.16, 530, 636.72, 540, ""),
			cell(636.72, 530, 684.48, 540, f.totalPlaces), cell(684.48, 530, 815.64, 540, "1 311,50"))
	}
	return [][]Cell{p1, p2}
}

var ok = fixture{n3: "3", totalPlaces: "1 024,00"}

func TestParseCells(t *testing.T) {
	doc, err := parseCells(ok.pages())
	if err != nil {
		t.Fatal(err)
	}
	if doc.Driver != "Иванов И. И." || len(doc.Invoices) != 1 {
		t.Fatalf("документ %+v", doc)
	}
	inv := doc.Invoices[0]
	if inv.No != "100" || inv.Date != "04.11.2026" || len(inv.Rows) != 3 || inv.TotalPlaces != 1024 || inv.TotalMass != 1311.5 {
		t.Fatalf("накладная %+v", inv)
	}
	want := Row{2, "Газпромнефть-центр=372(ДОСТ. ПОН.,ПЯТНИЦА)", "Московская обл, Трасса М-11, 75 км ( справа), АЗС",
		"8-900-000-00-01", "", 1000, 1288.002}
	if inv.Rows[1] != want {
		t.Fatalf("строка 2\n%+v\nожидалась\n%+v", inv.Rows[1], want)
	}

	pts := doc.Points()
	wantPts := []Point{{Address: want.Address, Recipients: []Recipient{{want.Recipient, []Ref{{"100", 2}, {"100", 3}}}},
		Phone: "8-900-000-00-01; Ирина", Comment: "после 9:00"}}
	if !reflect.DeepEqual(pts, wantPts) {
		t.Fatalf("точки\n%+v\nожидались\n%+v", pts, wantPts)
	}
}

func TestParseCellsErrors(t *testing.T) {
	cases := []struct {
		name string
		f    fixture
		want string
	}{
		{"пропуск № п/п", fixture{n3: "4", totalPlaces: "1 024,00"}, "стр. 2: накладная 100, № п/п «4», ожидался 3"},
		{"ИТОГО не сходится", fixture{n3: "3", totalPlaces: "1 025,00"}, "накладная 100: по строкам мест 1024"},
		{"нет ИТОГО", fixture{n3: "3", noTotal: true}, "накладная 100 не закрыта строкой ИТОГО"},
		{"нет водителя", fixture{n3: "3", totalPlaces: "1 024,00", noDriver: true}, "не найден водитель"},
		{"нет такой даты", fixture{n3: "3", totalPlaces: "1 024,00", date: "31.02.2026"}, "стр. 1: накладная 100: нет такой даты «31.02.2026»"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := parseCells(tc.f.pages())
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("ошибка %v, ожидалась %q", err, tc.want)
			}
		})
	}
}

// One address with different recipient spellings is one point listing every spelling with its rows.
func TestPointsRecipients(t *testing.T) {
	f := ok
	f.recipient3 = "Лукойл 50421"
	doc, err := parseCells(f.pages())
	if err != nil {
		t.Fatal(err)
	}
	pts := doc.Points()
	if len(pts) != 1 {
		t.Fatalf("точки %+v", pts)
	}
	want := []Recipient{{"Газпромнефть-центр=372(ДОСТ. ПОН.,ПЯТНИЦА)", []Ref{{"100", 2}}}, {"Лукойл 50421", []Ref{{"100", 3}}}}
	if !reflect.DeepEqual(pts[0].Recipients, want) {
		t.Fatalf("получатели\n%+v\nожидались\n%+v", pts[0].Recipients, want)
	}
	if got := pts[0].Recipient(); got != "Газпромнефть-центр=372(ДОСТ. ПОН.,ПЯТНИЦА); Лукойл 50421" {
		t.Fatalf("получатель %s", got)
	}
}

func TestRefs(t *testing.T) {
	got := Refs([]Ref{{"181492", 1}, {"181492", 2}, {"181500", 4}})
	if want := "накладная 181492, № п/п 1, 2; накладная 181500, № п/п 4"; got != want {
		t.Fatalf("%s, ожидалось %s", got, want)
	}
}

func TestNumber(t *testing.T) {
	for s, want := range map[string]float64{"4": 4, "20,4": 20.4, "1 288,002": 1288.002, "1 024,00": 1024} {
		if got, err := number(s); err != nil || got != want {
			t.Errorf("%q → %v, %v; ожидалось %v", s, got, err, want)
		}
	}
	if _, err := number(""); err == nil {
		t.Error("пустая строка — не число")
	}
}

func TestNumberRejectsNaNAndInf(t *testing.T) {
	for _, s := range []string{"NaN", "Inf", "-Inf", "1e999"} {
		if _, err := number(s); err == nil {
			t.Errorf("%q принято как число", s)
		}
	}
}

func TestFingerprint(t *testing.T) {
	fp := func(f fixture) string {
		t.Helper()
		doc, err := parseCells(f.pages())
		if err != nil {
			t.Fatal(err)
		}
		return doc.Fingerprint()
	}
	a, b := fp(ok), fp(ok)
	if a != b || len(a) != 64 {
		t.Fatalf("хэш одного содержимого: %q и %q", a, b)
	}
	changed := ok
	changed.recipient3 = "Газпромнефть-центр=373"
	if fp(changed) == a {
		t.Fatal("изменился получатель строки 3, а хэш тот же")
	}
}
