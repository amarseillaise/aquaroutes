// Package station identifies brand, number and region of a station from an invoice (SPEC.md, section 3).
package station

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Station is a station from a brand list; the format of data/seed/stations.json.
type Station struct {
	Brand  string  `json:"brand"`
	Region int     `json:"region"`
	Num    string  `json:"num"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Addr   string  `json:"addr"`
	ExtID  string  `json:"ext_id"`
}

// Brands.
const (
	GPN = "gpn"
	LK  = "lk"
	RN  = "rn"
	TN  = "tn"
)

var BrandName = map[string]string{GPN: "Газпромнефть", LK: "Лукойл", RN: "Роснефть", TN: "Татнефть"}

// Label is the short station name for the warehouse, "Лукойл №69474". A Rosneft code keeps only its
// digits with the leading zeros, as the warehouse writes it: "TN025" → "Роснефть №025".
func Label(id ID) string {
	num := id.Num
	if id.Brand == RN {
		num = reNotDigit.ReplaceAllString(num, "")
	}
	return BrandName[id.Brand] + " №" + num
}

// ID is the brand and station number from the "Получатель" (recipient) column.
type ID struct{ Brand, Num string }

var (
	reGPN    = regexp.MustCompile(`^Газпромнефть-центр(?: [^=]+)?=(\d+)`) // a branch may follow: "Газпромнефть-центр Н.Новгород=126"
	reLK     = regexp.MustCompile(`^Лукойл (\d{5})\b`)
	reTN     = regexp.MustCompile(`^Татнефть-АЗС-[А-Яа-яЁё]+ №\s*(\d+)`)
	reRNCode = regexp.MustCompile(`^[A-Z]{2}\d{3}$`)
	reRNNum  = regexp.MustCompile(`№\s*(\d+)`)
)

// Identify returns the brand and number for a recipient; false means an unbranded point (franchises etc.).
func Identify(recipient string) (ID, bool) {
	if m := reGPN.FindStringSubmatch(recipient); m != nil {
		return ID{GPN, NormNumber(m[1])}, true
	}
	if m := reLK.FindStringSubmatch(recipient); m != nil {
		return ID{LK, m[1]}, true
	}
	if m := reTN.FindStringSubmatch(recipient); m != nil {
		return ID{TN, NormNumber(m[1])}, true
	}
	if strings.HasPrefix(recipient, "РН-") {
		// The station code is a separate word like MR029 (letters may be Cyrillic look-alikes).
		for _, tok := range strings.Fields(recipient) {
			if n := NormNumber(tok); reRNCode.MatchString(n) {
				return ID{RN, n}, true
			}
		}
		if m := reRNNum.FindStringSubmatch(recipient); m != nil {
			return ID{RN, NormNumber(m[1])}, true
		}
	}
	return ID{}, false
}

var (
	reNumNoise = regexp.MustCompile(`АЗС|АЗК|№`)
	reAnySpace = regexp.MustCompile(`[\s\v\p{Z}\x{FEFF}]+`)
	reDigits   = regexp.MustCompile(`^\d+$`)
	reNotDigit = regexp.MustCompile(`\D`)
	cyrToLat   = strings.NewReplacer("А", "A", "В", "B", "С", "C", "Е", "E", "Н", "H", "К", "K", "М", "M", "О", "O", "Р", "P", "Т", "T", "Х", "X")
)

// NormNumber normalizes a station number: upper case, without "АЗС"/"АЗК"/"№" and spaces,
// Cyrillic look-alikes → Latin; purely numeric ones lose leading zeros.
func NormNumber(s string) string {
	t := strings.ToUpper(s)
	t = reNumNoise.ReplaceAllString(t, "")
	t = reAnySpace.ReplaceAllString(t, "")
	t = cyrToLat.Replace(t)
	if reDigits.MatchString(t) {
		if t = strings.TrimLeft(t, "0"); t == "" {
			t = "0"
		}
	}
	return t
}

// Zone lists the regions searched for a station: Moscow with its region, St Petersburg with its region.
func Zone(region int) []int {
	switch region {
	case 50, 77:
		return []int{50, 77}
	case 47, 78:
		return []int{47, 78}
	}
	return []int{region}
}

// Region is a subject of Russia from data/seed/regions.json.
type Region struct {
	Code    int      `json:"code"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

// Regions detects the subject code in a text.
type Regions struct {
	valid map[int]bool
	pats  []regionPattern
}

type regionPattern struct {
	code int
	re   *regexp.Regexp
}

func LoadRegions(data []byte) (*Regions, error) {
	var list []Region
	if err := json.Unmarshal(data, &list); err != nil {
		return nil, err
	}
	r := &Regions{valid: map[int]bool{}}
	for _, reg := range list {
		r.valid[reg.Code] = true
		for _, a := range reg.Aliases {
			re := regexp.MustCompile(`(^|[^а-яa-z-])` + regexp.QuoteMeta(lowerYo(a)) + `([^а-яa-z-]|$)`)
			r.pats = append(r.pats, regionPattern{reg.Code, re})
		}
	}
	return r, nil
}

func (r *Regions) Valid(code int) bool { return r.valid[code] }

// Codes returns all subjects mentioned in a text, matched on word boundaries,
// so "Москва" in `а/д "Москва-Дон"` does not count.
func (r *Regions) Codes(text string) []int {
	t := lowerYo(text)
	var out []int
	seen := map[int]bool{}
	for _, p := range r.pats {
		if !seen[p.code] && p.re.MatchString(t) {
			seen[p.code] = true
			out = append(out, p.code)
		}
	}
	return out
}

// Detect returns the region of an invoice address: the first comma-separated part where
// exactly one subject is found. 0 means undetected.
func (r *Regions) Detect(addr string) int {
	for _, part := range strings.Split(addr, ",") {
		if c := r.Codes(part); len(c) == 1 {
			return c[0]
		}
	}
	return 0
}

func lowerYo(s string) string { return strings.ReplaceAll(strings.ToLower(s), "ё", "е") }

var (
	reSpaces     = regexp.MustCompile(`\s+`)
	reEmptyParen = regexp.MustCompile(`\s*\(\s*\)\s*$`)
)

// AddrKey is the key of an unbranded point in the manual points: lower case, ё → е,
// collapsed spaces, "\" → "/", no empty "()" at the end.
func AddrKey(addr string) string {
	s := strings.ReplaceAll(lowerYo(addr), `\`, "/")
	s = strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	for reEmptyParen.MatchString(s) {
		s = reEmptyParen.ReplaceAllString(s, "")
	}
	return strings.TrimSpace(s)
}

// Sources of a station record.
const (
	SrcSeed     = "seed"
	SrcWeb      = "web"
	SrcDriver   = "driver"
	SrcGeocoder = "geocoder"
)

// Candidate is a station from the database with the source of its record.
type Candidate struct {
	Station
	Src string
}

// Match picks a station among the candidates from the zone of the invoice region (SPEC.md, 3.3).
// Coordinates entered by the driver win over the geocoder ones, and both win over brand lists:
// such records exist only because the lists had no single match. Several candidates are narrowed
// down by the exact region. Found only if exactly one remains; otherwise the count is returned.
func Match(cands []Candidate, region int) (Candidate, int) {
	for _, src := range []string{SrcDriver, SrcGeocoder} {
		var own []Candidate
		for _, c := range cands {
			if c.Src == src {
				own = append(own, c)
			}
		}
		if len(own) > 0 {
			cands = own
			break
		}
	}
	if len(cands) > 1 {
		var exact []Candidate
		for _, c := range cands {
			if c.Region == region {
				exact = append(exact, c)
			}
		}
		if len(exact) > 0 {
			cands = exact
		}
	}
	if len(cands) == 1 {
		return cands[0], 1
	}
	return Candidate{}, len(cands)
}
