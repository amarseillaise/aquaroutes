package brands

import (
	"os"
	"reflect"
	"testing"

	"aquaroutes/internal/station"
)

func regions(t *testing.T) *station.Regions {
	t.Helper()
	b, err := os.ReadFile("../../data/seed/regions.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := station.LoadRegions(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Per-brand normalization rules on small inline responses.
func TestNormalizeRules(t *testing.T) {
	cases := map[string]struct {
		raw  string
		want []station.Station
	}{
		// Lukoil: 5-digit stations only, region from the first two digits; no oil depots,
		// no foreign numbers, no zero coordinates.
		station.LK: {`{"GasStations":[
			{"GasStationId":1,"Latitude":54.7,"Longitude":38.1,"DisplayName":"АЗС №50421","PostCode":"142900","City":"г. Кашира","Street":null},
			{"GasStationId":2,"Latitude":55.1,"Longitude":61.3,"DisplayName":"Нефтебаза Челябинск","PostCode":null,"City":null,"Street":null},
			{"GasStationId":3,"Latitude":43.2,"Longitude":76.9,"DisplayName":"АЗС №99001","PostCode":null,"City":"Алматы","Street":null},
			{"GasStationId":4,"Latitude":0,"Longitude":0,"DisplayName":"АЗС №77001","PostCode":null,"City":null,"Street":null}]}`,
			[]station.Station{{Brand: station.LK, Region: 50, Num: "50421", Lat: 54.7, Lon: 38.1, Addr: "142900, г. Кашира", ExtID: "1"}}},
		// Rosneft: "АЗС 4" → "4", Cyrillic look-alikes → Latin, unknown region dropped.
		station.RN: {`{"data":{"stations":[
			{"id":10,"number":"АЗС 4","region":69,"address":" Тверь,  Ореховая ул ","coordinate":{"lat":56.85,"lng":35.9}},
			{"id":11,"number":"МС009","region":50,"address":"Москва","coordinate":{"lat":55.5,"lng":37.5}},
			{"id":12,"number":"АЗС 7","region":0,"address":"Абхазия","coordinate":{"lat":43,"lng":41}}]}}`,
			[]station.Station{
				{Brand: station.RN, Region: 69, Num: "4", Lat: 56.85, Lon: 35.9, Addr: "Тверь, Ореховая ул", ExtID: "10"},
				{Brand: station.RN, Region: 50, Num: "MC009", Lat: 55.5, Lon: 37.5, Addr: "Москва", ExtID: "11"}}},
		// Tatneft: region by subject name; Tatarstan districts → 16; unknown region dropped.
		station.TN: {`{"data":[
			{"id":2,"lat":54.9,"lon":52.3,"region":"Альметьевский район","number":14,"address":"Республика Татарстан, г. Альметьевск"},
			{"id":3,"lat":56.8,"lon":35.9,"region":"Тверская область","number":148,"address":"Тверь"},
			{"id":4,"lat":54.7,"lon":56.2,"region":"Неизвестно где","number":5,"address":"Где-то"}]}`,
			[]station.Station{
				{Brand: station.TN, Region: 16, Num: "14", Lat: 54.9, Lon: 52.3, Addr: "Республика Татарстан, г. Альметьевск", ExtID: "2"},
				{Brand: station.TN, Region: 69, Num: "148", Lat: 56.8, Lon: 35.9, Addr: "Тверь", ExtID: "3"}}},
	}
	reg := regions(t)
	for _, src := range All() {
		t.Run(src.Brand, func(t *testing.T) {
			tc := cases[src.Brand]
			got, err := src.Normalize([]byte(tc.raw), reg)
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Fatalf("станции\n%+v\nожидались\n%+v", got, tc.want)
			}
		})
	}
}

func TestNormalizeRejectsForeignFormat(t *testing.T) {
	reg := regions(t)
	for _, src := range All() {
		if _, err := src.Normalize([]byte(`{"something":"else"}`), reg); err == nil {
			t.Errorf("%s: чужой формат принят", src.Brand)
		}
		if _, err := src.Normalize([]byte(`<html>`), reg); err == nil {
			t.Errorf("%s: HTML принят", src.Brand)
		}
	}
}
