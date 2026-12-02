package invoice

import (
	"bytes"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/ledongthuc/pdf"
)

// minimalPDF — одностраничный PDF с заданным потоком содержимого и шрифтом Helvetica.
func minimalPDF(content string) []byte {
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 200 200] /Resources << /Font << /F1 4 0 R >> >> /Contents 5 0 R >>",
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica /Encoding /WinAnsiEncoding >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(content), content),
	}
	var b bytes.Buffer
	b.WriteString("%PDF-1.4\n")
	offs := make([]int, len(objs))
	for i, o := range objs {
		offs[i] = b.Len()
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	xref := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, xref)
	return b.Bytes()
}

func extractOne(t *testing.T, content string) ([]Cell, error) {
	t.Helper()
	data := minimalPDF(content)
	r, err := pdf.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		t.Fatal(err)
	}
	return extractPage(r.Page(1))
}

func TestExtractPage(t *testing.T) {
	cells, err := extractOne(t, "q 0 0 200 200 re W n "+
		"q 10 10 100 20 re W n BT /F1 8 Tf 12 24 Td (He) Tj ET BT /F1 8 Tf 12 14 Td [(wor) -20 (ld)] TJ ET Q "+
		"q 110 10 50 20 re W n Q 1 w 10 10 m 110 10 l S Q")
	if err != nil {
		t.Fatal(err)
	}
	want := []Cell{
		{Clip: Rect{0, 0, 200, 200}},
		{Clip: Rect{10, 10, 110, 30}, Runs: []Run{{12, 24, "He"}, {12, 14, "world"}}},
		{Clip: Rect{110, 10, 160, 30}},
	}
	if !reflect.DeepEqual(cells, want) {
		t.Fatalf("ячейки\n%+v\nожидались\n%+v", cells, want)
	}
}

func TestExtractPageRejectsForeignForm(t *testing.T) {
	cases := map[string]string{
		"1 0 0 1 0 0 cm":                             `неожиданный оператор PDF "cm"`,
		"BT /F1 8 Tf 1 1 Td (x) Tj ET":               "текст вне клип-области",
		"q 0 0 10 10 re 20 20 5 5 re W n Q":          "клип-область не из одного прямоугольника",
		"q 0 0 10 10 re W n BT 1 1 Td (x) Tj ET Q":   "Tj до выбора шрифта",
		"q 0 0 10 10 re W n BT /F1 8 Tf ET (x) Tj Q": "Tj вне BT/ET",
		"Q": "Q без q",
	}
	for content, want := range cases {
		_, err := extractOne(t, content)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: ошибка %v, ожидалась %q", content, err, want)
		}
	}
}

func TestParseRejectsNonInvoice(t *testing.T) {
	if _, err := Parse([]byte("not a pdf")); err == nil || !strings.HasPrefix(err.Error(), "не PDF") {
		t.Errorf("не PDF: ошибка %v", err)
	}
	_, err := Parse(minimalPDF("q 0 0 100 20 re W n BT /F1 8 Tf 2 2 Td (Hello) Tj ET Q"))
	if err == nil || !strings.Contains(err.Error(), "не найдено ни одной «Накладной на перевозку»") {
		t.Errorf("чужой PDF: ошибка %v", err)
	}
}
