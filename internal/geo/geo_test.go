package geo

import (
	"math"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for in, want := range map[string]Point{
		"55.123456, 37.123456": {55.123456, 37.123456},
		" 55.1,37.2 ":          {55.1, 37.2},
		"55.1 37.2":            {55.1, 37.2},
		"-33.5; 151":           {-33.5, 151},
	} {
		got, err := Parse(in)
		if err != nil || got != want {
			t.Errorf("%q → %v, %v; ожидалось %v", in, got, err, want)
		}
	}
	for in, want := range map[string]string{
		"55,1 37,2":           "нужны координаты",
		"Тверь, ул. Ленина 1": "нужны координаты",
		"95.1, 37.2":          "широта",
		"55.1, 190":           "долгота",
	} {
		if _, err := Parse(in); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: ошибка %v, ожидалась «%s»", in, err, want)
		}
	}
}

func TestDistance(t *testing.T) {
	// Depot → a point in Tver: 193.57 km by equirectangular projection, computed separately.
	d := Distance(Point{55.477931, 37.729563}, Point{56.934483, 36.015498})
	if math.Abs(d-193_570) > 100 {
		t.Fatalf("расстояние %.0f м", d)
	}
}
