// Package brands fetches fresh Lukoil, Rosneft and Tatneft station lists (SPEC.md, section 7.2).
// The endpoints are undocumented: any format deviation is an explicit error.
package brands

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"aquaroutes/internal/station"
)

// Source is the station list of one brand.
type Source struct {
	Brand string
	URL   string
	parse func(raw []byte, regions *station.Regions) ([]station.Station, error)
}

// All returns the sources that have adapters; gpn has none.
func All() []Source {
	return []Source{
		{station.LK, "https://auto.lukoil.ru/api/cartography/GetSearchObjects?form=gasStation", parseLK},
		{station.RN, "https://rosneft-azs.ru/front-api/stations", parseRN},
		{station.TN, "https://api.gs.tatneft.ru/api/v2/azs/", parseTN},
	}
}

// Normalize converts a brand API response into stations and drops records without
// a Russian region, a number or coordinates.
func (s Source) Normalize(raw []byte, regions *station.Regions) ([]station.Station, error) {
	all, err := s.parse(raw, regions)
	if err != nil {
		return nil, fmt.Errorf("%s: формат ответа: %w", s.Brand, err)
	}
	out := all[:0]
	for _, st := range all {
		if regions.Valid(st.Region) && st.Num != "" && st.Lat != 0 && st.Lon != 0 {
			out = append(out, st)
		}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%s: в ответе нет ни одной станции", s.Brand)
	}
	return out, nil
}

// Fetch downloads and normalizes the list.
func (s Source) Fetch(ctx context.Context, client *http.Client, regions *station.Regions) ([]station.Station, error) {
	ctx, cancel := context.WithTimeout(ctx, 60*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.URL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Brand, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s: HTTP %d", s.Brand, resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("%s: %w", s.Brand, err)
	}
	return s.Normalize(raw, regions)
}

var (
	reLKName  = regexp.MustCompile(`^АЗС №\d{5}$`)
	reNonDig  = regexp.MustCompile(`\D`)
	reAnyWS   = regexp.MustCompile(`[\s\v\p{Z}\x{FEFF}]+`)
	reEdgeWS  = regexp.MustCompile(`^[\s\v\p{Z}\x{FEFF},]+|[\s\v\p{Z}\x{FEFF},]+$`)
	tatarstan = "татарстан"
)

// clean collapses whitespace and trims spaces and commas at both ends.
func clean(s string) string {
	return reEdgeWS.ReplaceAllString(reAnyWS.ReplaceAllString(s, " "), "")
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Lukoil: only stations with a 5-digit number (no oil depots, no foreign ones); region is the first 2 digits.
func parseLK(raw []byte, _ *station.Regions) ([]station.Station, error) {
	var v struct {
		GasStations *[]struct {
			GasStationID           int64
			Latitude, Longitude    float64
			DisplayName            string
			PostCode, City, Street *string
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if v.GasStations == nil {
		return nil, fmt.Errorf("нет поля GasStations")
	}
	var out []station.Station
	for _, s := range *v.GasStations {
		if !reLKName.MatchString(strings.TrimSpace(s.DisplayName)) {
			continue
		}
		num := reNonDig.ReplaceAllString(s.DisplayName, "")
		region, _ := strconv.Atoi(num[:2])
		out = append(out, station.Station{
			Brand: station.LK, Region: region, Num: num, Lat: s.Latitude, Lon: s.Longitude,
			Addr:  clean(str(s.PostCode) + ", " + str(s.City) + ", " + str(s.Street)),
			ExtID: strconv.FormatInt(s.GasStationID, 10),
		})
	}
	return out, nil
}

// Rosneft: the region is the subject code in the response, the number is normalized ("АЗС 2" → "2").
func parseRN(raw []byte, _ *station.Regions) ([]station.Station, error) {
	var v struct {
		Data *struct {
			Stations []struct {
				ID         int64
				Number     string
				Region     int
				Address    string
				Coordinate struct{ Lat, Lng float64 }
			}
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if v.Data == nil {
		return nil, fmt.Errorf("нет поля data")
	}
	var out []station.Station
	for _, s := range v.Data.Stations {
		out = append(out, station.Station{
			Brand: station.RN, Region: s.Region, Num: station.NormNumber(s.Number),
			Lat: s.Coordinate.Lat, Lon: s.Coordinate.Lng, Addr: clean(s.Address), ExtID: strconv.FormatInt(s.ID, 10),
		})
	}
	return out, nil
}

// Tatneft: the region is a subject name; districts and towns of Tatarstan map to 16.
func parseTN(raw []byte, regions *station.Regions) ([]station.Station, error) {
	var v struct {
		Data *[]struct {
			ID              int64
			Lat, Lon        float64
			Region, Address string
			Number          json.Number
		}
	}
	if err := json.Unmarshal(raw, &v); err != nil {
		return nil, err
	}
	if v.Data == nil {
		return nil, fmt.Errorf("нет поля data")
	}
	var out []station.Station
	for _, s := range *v.Data {
		region := -1
		switch c := regions.Codes(s.Region); {
		case len(c) == 1:
			region = c[0]
		case len(c) == 0 && strings.Contains(strings.ToLower(s.Address), tatarstan):
			region = 16
		}
		out = append(out, station.Station{
			Brand: station.TN, Region: region, Num: station.NormNumber(s.Number.String()),
			Lat: s.Lat, Lon: s.Lon, Addr: clean(s.Address), ExtID: strconv.FormatInt(s.ID, 10),
		})
	}
	return out, nil
}
