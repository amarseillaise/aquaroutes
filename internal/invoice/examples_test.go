//go:build examples

// Suite on the real invoices routes-examples/*.pdf. They are not in git (personal data),
// hence a separate suite: go test -tags examples ./internal/invoice
// Missing files make the test fail rather than skip.
package invoice

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"testing"
)

// Re-exporting the same invoice changes the PDF bytes (libHaru writes a new /ID into the trailer)
// but not the cache key; different invoices have different keys.
func TestExamplesFingerprint(t *testing.T) {
	files, _ := filepath.Glob("../../routes-examples/*.pdf")
	if len(files) != 4 {
		t.Fatalf("найдено %d PDF, нужно 4", len(files))
	}
	reID := regexp.MustCompile(`/ID\s*\[\s*<([0-9A-Fa-f])`)
	seen := map[string]string{}
	for _, f := range files {
		data, err := os.ReadFile(f)
		if err != nil {
			t.Fatal(err)
		}
		m := reID.FindSubmatchIndex(data)
		if m == nil {
			t.Fatalf("%s: нет /ID в трейлере", f)
		}
		reexport := bytes.Clone(data)
		if reexport[m[2]] == '0' {
			reexport[m[2]] = '1'
		} else {
			reexport[m[2]] = '0'
		}
		a, err := Parse(data)
		if err != nil {
			t.Fatal(err)
		}
		b, err := Parse(reexport)
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Equal(data, reexport) || a.Fingerprint() != b.Fingerprint() {
			t.Errorf("%s: повторная выгрузка дала другой ключ", f)
		}
		if prev, dup := seen[a.Fingerprint()]; dup {
			t.Errorf("одинаковый ключ у %s и %s", prev, f)
		}
		seen[a.Fingerprint()] = f
	}
}

func TestExamples(t *testing.T) {
	var gt struct {
		Points []struct{ Recipient, Address string }
	}
	b, err := os.ReadFile("../../routes-examples/ground-truth.json")
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, &gt); err != nil {
		t.Fatal(err)
	}
	truth := map[string]bool{}
	for _, p := range gt.Points {
		truth[p.Recipient+" | "+p.Address] = true
	}

	cases := []struct {
		date     string
		invoices map[string]int // number → rows
		points   int
	}{
		{"04_11_2026", map[string]int{"179990": 38, "180009": 1}, 9},
		{"09_11_2026", map[string]int{"180275": 91}, 28},
		{"11_11_2026", map[string]int{"180365": 88}, 25},
		{"16_11_2026", map[string]int{"180620": 38}, 9},
	}
	seen := map[string]bool{}
	for _, tc := range cases {
		t.Run(tc.date, func(t *testing.T) {
			files, _ := filepath.Glob("../../routes-examples/*_" + tc.date + ".pdf")
			if len(files) != 1 {
				t.Fatalf("PDF за %s: найдено %d файлов, нужен 1", tc.date, len(files))
			}
			data, err := os.ReadFile(files[0])
			if err != nil {
				t.Fatal(err)
			}
			doc, err := Parse(data)
			if err != nil {
				t.Fatal(err)
			}
			if doc.Driver == "" {
				t.Error("нет водителя")
			}
			got := map[string]int{}
			for _, inv := range doc.Invoices {
				got[inv.No] = len(inv.Rows)
			}
			if len(got) != len(tc.invoices) {
				t.Errorf("накладные %v, ожидались %v", got, tc.invoices)
			}
			for no, n := range tc.invoices {
				if got[no] != n {
					t.Errorf("накладная %s: строк %d, ожидалось %d", no, got[no], n)
				}
			}
			pts, err := doc.Points()
			if err != nil {
				t.Fatal(err)
			}
			if len(pts) != tc.points {
				t.Errorf("точек %d, ожидалось %d", len(pts), tc.points)
			}
			for _, p := range pts {
				k := p.Recipient + " | " + p.Address
				seen[k] = true
				if !truth[k] {
					t.Errorf("точки нет в эталоне: %s", k)
				}
			}
		})
	}
	for k := range truth {
		if !seen[k] {
			t.Errorf("точка эталона не встретилась ни в одной накладной: %s", k)
		}
	}
}
