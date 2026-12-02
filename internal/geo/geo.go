// Package geo handles coordinates and distances.
package geo

import (
	"fmt"
	"math"
	"regexp"
	"strconv"
)

type Point struct {
	Lat float64 `json:"lat"`
	Lon float64 `json:"lon"`
}

func (p Point) String() string { return fmt.Sprintf("%.6f, %.6f", p.Lat, p.Lon) }

// Distance is the great-circle distance in meters.
func Distance(a, b Point) float64 {
	const r = 6371008.8
	rad := math.Pi / 180
	dLat, dLon := (b.Lat-a.Lat)*rad, (b.Lon-a.Lon)*rad
	h := math.Sin(dLat/2)*math.Sin(dLat/2) + math.Cos(a.Lat*rad)*math.Cos(b.Lat*rad)*math.Sin(dLon/2)*math.Sin(dLon/2)
	return 2 * r * math.Asin(math.Sqrt(h))
}

var reCoords = regexp.MustCompile(`^\s*(-?\d{1,3}(?:\.\d+)?)\s*[,;\s]\s*(-?\d{1,3}(?:\.\d+)?)\s*$`)

// Parse reads "55.123456, 37.123456": latitude, longitude, decimal point.
func Parse(s string) (Point, error) {
	m := reCoords.FindStringSubmatch(s)
	if m == nil {
		return Point{}, fmt.Errorf("нужны координаты в виде «55.123456, 37.123456»")
	}
	lat, _ := strconv.ParseFloat(m[1], 64)
	lon, _ := strconv.ParseFloat(m[2], 64)
	if lat < -90 || lat > 90 {
		return Point{}, fmt.Errorf("широта %v вне пределов −90…90", lat)
	}
	if lon < -180 || lon > 180 {
		return Point{}, fmt.Errorf("долгота %v вне пределов −180…180", lon)
	}
	return Point{lat, lon}, nil
}
