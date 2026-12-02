package report

import (
	"bytes"
	_ "embed"
	"fmt"

	"github.com/go-pdf/fpdf"
	"github.com/skip2/go-qrcode"
)

// DejaVu Sans is a free font with Cyrillic; the license is fonts/LICENSE.
var (
	//go:embed fonts/DejaVuSans.ttf
	fontRegular []byte
	//go:embed fonts/DejaVuSans-Bold.ttf
	fontBold []byte
)

const (
	font     = "dejavu"
	lineH    = 3.6 // mm per line at 8 pt
	pad      = 0.8
	qrSize   = 45.0
	fontSize = 8
)

type column struct {
	title string
	w     float64
	align string
}

// A4 landscape with 10 mm margins: the table is 277 mm wide.
var columns = []column{
	{"№", 8, "C"}, {"Получатель", 52, "L"}, {"Адрес", 100, "L"}, {"Телефон", 48, "L"},
	{"Комментарий", 35, "L"}, {"Км", 16, "R"}, {"Время", 18, "R"},
}

// PDF renders the route: header, table in visiting order, totals, QR codes of the links, off-route points, attribution.
func PDF(r Route) ([]byte, error) {
	f := fpdf.New("L", "mm", "A4", "")
	f.AddUTF8FontFromBytes(font, "", fontRegular)
	f.AddUTF8FontFromBytes(font, "B", fontBold)
	f.SetMargins(10, 10, 10)
	f.SetAutoPageBreak(false, 0)
	f.AliasNbPages("{nb}")
	f.SetFooterFunc(func() {
		f.SetXY(10, -9)
		f.SetFont(font, "", 7)
		f.CellFormat(200, 4, "Маршруты: "+r.Attribution, "", 0, "L", false, 0, "")
		f.CellFormat(77, 4, fmt.Sprintf("стр. %d из {nb}", f.PageNo()), "", 0, "R", false, 0, "")
	})
	_, pageH := f.GetPageSize()
	bottom := pageH - 12
	f.AddPage()

	f.SetFont(font, "B", 12)
	f.CellFormat(0, 6, "Маршрут — "+r.Title(), "", 1, "L", false, 0, "")
	f.SetFont(font, "", 9)
	f.CellFormat(0, 5, fmt.Sprintf("Водитель: %s · %s, %s, %s", r.Driver, points(len(r.Stops)), Km(r.DistanceM), Duration(r.DurationS)), "", 1, "L", false, 0, "")
	f.Ln(2)

	header := func() {
		f.SetFont(font, "B", fontSize)
		texts := make([]string, len(columns))
		for i, c := range columns {
			texts[i] = c.title
		}
		row(f, texts, true)
		f.SetFont(font, "", fontSize)
	}
	ensure := func(h float64, withHeader bool) {
		if f.GetY()+h > bottom {
			f.AddPage()
			if withHeader {
				header()
			}
		}
	}

	header()
	for _, s := range r.Stops {
		cells := []string{fmt.Sprint(s.N), s.Recipient, s.Address, s.Phone, s.Comment, Km(s.DistanceM), Duration(s.DurationS)}
		ensure(rowHeight(f, cells), true)
		row(f, cells, false)
	}
	back := []string{"", "Возврат в депо", "", "", "", Km(r.ReturnM), Duration(r.ReturnS)}
	ensure(rowHeight(f, back), true)
	row(f, back, false)

	f.Ln(2)
	ensure(6, false)
	f.SetFont(font, "B", 10)
	f.CellFormat(0, 6, fmt.Sprintf("Итого: %s, %s в пути.", Km(r.DistanceM), Duration(r.DurationS)), "", 1, "L", false, 0, "")

	// QR codes of the links in a row.
	f.Ln(2)
	ensure(qrSize+10, false)
	f.SetFont(font, "", 8)
	y := f.GetY()
	for i, l := range r.Links {
		png, err := qrcode.Encode(l.URL, qrcode.Low, 512)
		if err != nil {
			return nil, fmt.Errorf("QR-код ссылки %d: %w", i+1, err)
		}
		name := fmt.Sprintf("qr%d", i)
		opts := fpdf.ImageOptions{ImageType: "PNG"}
		f.RegisterImageOptionsReader(name, opts, bytes.NewReader(png))
		x := 10 + float64(i)*(qrSize+12)
		if x+qrSize > 287 {
			return nil, fmt.Errorf("ссылок %d — не помещаются в ряд", len(r.Links))
		}
		f.ImageOptions(name, x, y, qrSize, qrSize, false, opts, 0, "")
		f.SetXY(x, y+qrSize+1)
		label := "Маршрут в Яндекс.Картах"
		if len(r.Links) > 1 {
			label = fmt.Sprintf("Часть %d: %s", i+1, r.LinkLabel(l))
		}
		f.CellFormat(qrSize+10, 4, label, "", 0, "L", false, 0, "")
	}
	f.SetXY(10, y+qrSize+6)

	if len(r.Skipped) > 0 {
		f.Ln(3)
		ensure(12, false)
		f.SetFont(font, "B", 10)
		f.CellFormat(0, 6, "Вне маршрута", "", 1, "L", false, 0, "")
		f.SetFont(font, "", fontSize)
		for _, s := range r.Skipped {
			cells := []string{"—", s.Recipient, s.Address, s.Phone, s.Comment, "", ""}
			ensure(rowHeight(f, cells), false)
			row(f, cells, false)
		}
	}

	if f.Err() {
		return nil, f.Error()
	}
	var buf bytes.Buffer
	if err := f.Output(&buf); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func wrap(f *fpdf.Fpdf, text string, w float64) []string {
	if text == "" {
		return []string{""}
	}
	return f.SplitText(text, w-2*pad)
}

func rowHeight(f *fpdf.Fpdf, cells []string) float64 {
	n := 1
	for i, c := range columns {
		n = max(n, len(wrap(f, cells[i], c.w)))
	}
	return float64(n)*lineH + 2*pad
}

// row draws a table row, wrapping text inside cells.
func row(f *fpdf.Fpdf, cells []string, fill bool) {
	h := rowHeight(f, cells)
	x, y := f.GetX(), f.GetY()
	if fill {
		f.SetFillColor(230, 230, 230)
	}
	for i, c := range columns {
		style := "D"
		if fill {
			style = "FD"
		}
		f.Rect(x, y, c.w, h, style)
		for j, line := range wrap(f, cells[i], c.w) {
			f.SetXY(x+pad, y+pad+float64(j)*lineH)
			f.CellFormat(c.w-2*pad, lineH, line, "", 0, c.align, false, 0, "")
		}
		x += c.w
	}
	f.SetXY(10, y+h)
}
