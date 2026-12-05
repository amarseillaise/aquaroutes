package station

import (
	"encoding/json"
	"math"
	"os"
	"testing"
)

func load(t *testing.T, path string, v any) {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(b, v); err != nil {
		t.Fatal(err)
	}
}

func regions(t *testing.T) *Regions {
	t.Helper()
	b, err := os.ReadFile("../../data/seed/regions.json")
	if err != nil {
		t.Fatal(err)
	}
	r, err := LoadRegions(b)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// Every ground-truth point resolves from the seed data: the 58 branded ones uniquely
// and within 150 m, the 5 unbranded ones by address key in the manual points.
func TestGroundTruthResolvesFromSeed(t *testing.T) {
	var gt struct {
		Points []struct {
			Recipient, Address string
			Lat, Lon           float64
		}
	}
	var seed struct{ Stations []Station }
	var manual struct {
		Points []struct{ Addr string }
	}
	load(t, "../../routes-examples/ground-truth.json", &gt)
	load(t, "../../data/seed/stations.json", &seed)
	load(t, "../../data/seed/manual-points.json", &manual)
	reg := regions(t)
	manualKeys := map[string]bool{}
	for _, p := range manual.Points {
		manualKeys[AddrKey(p.Addr)] = true
	}

	branded, unbranded := 0, 0
	for _, p := range gt.Points {
		id, ok := Identify(p.Recipient)
		if !ok {
			unbranded++
			if !manualKeys[AddrKey(p.Address)] {
				t.Errorf("без бренда и нет в ручных точках: %s | %s", p.Recipient, p.Address)
			}
			continue
		}
		branded++
		region := reg.Detect(p.Address)
		var cands []Candidate
		for _, s := range seed.Stations {
			if s.Brand != id.Brand || s.Num != id.Num {
				continue
			}
			for _, z := range Zone(region) {
				if s.Region == z {
					cands = append(cands, Candidate{s, SrcSeed})
				}
			}
		}
		c, n := Match(cands, region)
		if n != 1 {
			t.Errorf("%s (%s %s, регион %d): кандидатов %d", p.Recipient, id.Brand, id.Num, region, n)
			continue
		}
		d := math.Hypot((c.Lon-p.Lon)*math.Cos(p.Lat*math.Pi/180), c.Lat-p.Lat) * 111195
		if d > 150 {
			t.Errorf("%s: %.0f м от эталона", p.Recipient, d)
		}
	}
	if branded != 58 || unbranded != 5 {
		t.Errorf("с брендом %d, без бренда %d; ожидалось 58 и 5", branded, unbranded)
	}
}

func TestIdentify(t *testing.T) {
	for in, want := range map[string]ID{
		"Газпромнефть-центр=43":                      {GPN, "43"},
		"Газпромнефть-центр=372(ДОСТ. ПОН.,ПЯТНИЦА)": {GPN, "372"},
		"Газпромнефть-центр Н.Новгород=126":          {GPN, "126"},
		"Лукойл 50421 ср, пт А с 9,00 до 17.00":      {LK, "50421"},
		"Татнефть-АЗС-Запад №148":                    {TN, "148"},
		"РН-Москва (АЗК №29) MR029":                  {RN, "MR029"},
		"РН-Москва (АЗК №29) МR029":                  {RN, "MR029"}, // Cyrillic М
		"РН-Тверь АЗC №4":                            {RN, "4"},     // Latin C
		"РН-Москва ТС251":                            {RN, "TC251"},
	} {
		got, ok := Identify(in)
		if !ok || got != want {
			t.Errorf("%q → %v %v, ожидалось %v", in, got, ok, want)
		}
	}
	for _, in := range []string{"Золотая Середина=ООО(№12052)", "СПАРТИВЕНТО=ООО №12485( Франшиза ГПН)", "Дженерал Пауэр=ООО", "Лукойл АЗС"} {
		if id, ok := Identify(in); ok {
			t.Errorf("%q → %v, ожидалась точка без бренда", in, id)
		}
	}
}

func TestDetect(t *testing.T) {
	r := regions(t)
	for in, want := range map[string]int{
		"140560, Московская обл, Озерский р-н, Озеры г, Свердлова ул ()": 50,
		"Москва г, пос. Щаповское, д. Троицкое, дом № 2Б":                77,
		"Тверская обл, Калининский р-н, Александровка д":                 69,
		"Московская обл, Каширский р-н, 116км а/д \"Москва-Дон\" ()":     50,
		"117588, ФАД - М4 \"Дон\", 127км + 600 м (слева) ()":             0,
	} {
		if got := r.Detect(in); got != want {
			t.Errorf("%q → %d, ожидалось %d", in, got, want)
		}
	}
}

func TestMatch(t *testing.T) {
	c := func(region int, src string, lat float64) Candidate {
		return Candidate{Station{Brand: GPN, Region: region, Num: "1", Lat: lat}, src}
	}
	if got, n := Match([]Candidate{c(50, SrcSeed, 1), c(77, SrcSeed, 2)}, 77); n != 1 || got.Lat != 2 {
		t.Errorf("две в зоне → по точному региону: %v %d", got, n)
	}
	if _, n := Match([]Candidate{c(50, SrcSeed, 1), c(50, SrcSeed, 2)}, 50); n != 2 {
		t.Errorf("две в одном регионе — неоднозначно, получено %d", n)
	}
	if got, n := Match([]Candidate{c(50, SrcSeed, 1), c(50, SrcDriver, 3)}, 50); n != 1 || got.Lat != 3 {
		t.Errorf("введённая водителем важнее списка: %v %d", got, n)
	}
	if got, n := Match([]Candidate{c(50, SrcSeed, 1), c(50, SrcSeed, 2), c(50, SrcGeocoder, 4)}, 50); n != 1 || got.Lat != 4 {
		t.Errorf("найденная геокодером важнее неоднозначного списка: %v %d", got, n)
	}
	if got, n := Match([]Candidate{c(50, SrcGeocoder, 4), c(50, SrcDriver, 3)}, 50); n != 1 || got.Lat != 3 {
		t.Errorf("введённая водителем важнее геокодера: %v %d", got, n)
	}
	if _, n := Match(nil, 50); n != 0 {
		t.Errorf("пусто: %d", n)
	}
}

func TestNormNumberAndAddrKey(t *testing.T) {
	for in, want := range map[string]string{"АЗС 2": "2", "007": "7", "0": "0", "ТС251": "TC251", "110/1": "110/1", "№ 12": "12"} {
		if got := NormNumber(in); got != want {
			t.Errorf("NormNumber(%q) = %q, ожидалось %q", in, got, want)
		}
	}
	if got := AddrKey("  Москва Г,  ул. Ёлочная\\5 ( ) "); got != "москва г, ул. елочная/5" {
		t.Errorf("AddrKey = %q", got)
	}
}

func TestLabel(t *testing.T) {
	for id, want := range map[ID]string{
		{GPN, "372"}:  "Газпромнефть №372",
		{LK, "69474"}: "Лукойл №69474",
		{TN, "172"}:   "Татнефть №172",
		{RN, "TN025"}: "Роснефть №025",
		{RN, "TC252"}: "Роснефть №252",
		{RN, "4"}:     "Роснефть №4",
	} {
		if got := Label(id); got != want {
			t.Errorf("%v → %s, ожидалось %s", id, got, want)
		}
	}
}
