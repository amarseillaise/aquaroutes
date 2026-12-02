// Package brands — свежие списки АЗС Лукойла, Роснефти и Татнефти (SPEC.md, раздел 7.2).
// Эндпоинты недокументированные: любое отклонение формата — явная ошибка.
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

// Source — список станций одного бренда.
type Source struct {
	Brand string
	URL   string
	parse func(raw []byte, regions *station.Regions) ([]station.Station, error)
}

// All — источники с адаптерами; для gpn адаптера нет.
func All() []Source {
	return []Source{
		{station.LK, "https://auto.lukoil.ru/api/cartography/GetSearchObjects?form=gasStation", parseLK},
		{station.RN, "https://rosneft-azs.ru/front-api/stations", parseRN},
		{station.TN, "https://api.gs.tatneft.ru/api/v2/azs/", parseTN},
	}
}

// Normalize переводит ответ API бренда в станции; отбрасывает записи без региона РФ,
// номера или координат.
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

// Fetch скачивает и нормализует список.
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

// clean — пробелы схлопнуты, по краям без пробелов и запятых.
func clean(s string) string {
	return reEdgeWS.ReplaceAllString(reAnyWS.ReplaceAllString(s, " "), "")
}

func str(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// Лукойл: только АЗС с 5-значным номером (без нефтебаз и зарубежных); регион — первые 2 цифры.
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

// Роснефть: регион — код субъекта в ответе, номер нормализуется («АЗС 2» → «2»).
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

// Татнефть: регион — название субъекта; районы и города Татарстана → 16.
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
