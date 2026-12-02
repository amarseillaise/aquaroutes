// Package station — бренд, номер и регион АЗС из накладной (SPEC.md, раздел 3).
package station

import (
	"encoding/json"
	"regexp"
	"strings"
)

// Station — АЗС из списка бренда; формат data/seed/stations.json.
type Station struct {
	Brand  string  `json:"brand"`
	Region int     `json:"region"`
	Num    string  `json:"num"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
	Addr   string  `json:"addr"`
	ExtID  string  `json:"ext_id"`
}

// Бренды.
const (
	GPN = "gpn"
	LK  = "lk"
	RN  = "rn"
	TN  = "tn"
)

var BrandName = map[string]string{GPN: "Газпромнефть", LK: "Лукойл", RN: "Роснефть", TN: "Татнефть"}

// ID — бренд и номер станции из колонки «Получатель».
type ID struct{ Brand, Num string }

var (
	reGPN    = regexp.MustCompile(`^Газпромнефть-центр=(\d+)`)
	reLK     = regexp.MustCompile(`^Лукойл (\d{5})\b`)
	reTN     = regexp.MustCompile(`^Татнефть-АЗС-[А-Яа-яЁё]+ №\s*(\d+)`)
	reRNCode = regexp.MustCompile(`^[A-Z]{2}\d{3}$`)
	reRNNum  = regexp.MustCompile(`№\s*(\d+)`)
)

// Identify — бренд и номер по получателю. false — точка без бренда (франшизы и т. п.).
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
		// Код станции — отдельное слово вида MR029 (буквы бывают кириллическими двойниками).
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
	cyrToLat   = strings.NewReplacer("А", "A", "В", "B", "С", "C", "Е", "E", "Н", "H", "К", "K", "М", "M", "О", "O", "Р", "P", "Т", "T", "Х", "X")
)

// NormNumber — номер станции: верхний регистр, без «АЗС»/«АЗК»/«№» и пробелов,
// кириллические двойники → латиница; у чисто цифровых — без ведущих нулей.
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

// Zone — регионы, среди которых ищется станция: Москва с областью, Петербург с областью.
func Zone(region int) []int {
	switch region {
	case 50, 77:
		return []int{50, 77}
	case 47, 78:
		return []int{47, 78}
	}
	return []int{region}
}

// Region — субъект РФ из data/seed/regions.json.
type Region struct {
	Code    int      `json:"code"`
	Name    string   `json:"name"`
	Aliases []string `json:"aliases"`
}

// Regions определяет код субъекта по тексту.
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

// Codes — все субъекты, упомянутые в тексте; сопоставление по границам слов,
// так что «Москва» в «а/д "Москва-Дон"» не считается.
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

// Detect — регион адреса накладной: первый фрагмент через запятую, где однозначно
// нашёлся субъект. 0 — не определён.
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

// AddrKey — ключ точки без бренда в справочнике ручных точек: нижний регистр, ё → е,
// схлопнутые пробелы, «\» → «/», без пустых «()» в конце.
func AddrKey(addr string) string {
	s := strings.ReplaceAll(lowerYo(addr), `\`, "/")
	s = strings.TrimSpace(reSpaces.ReplaceAllString(s, " "))
	for reEmptyParen.MatchString(s) {
		s = reEmptyParen.ReplaceAllString(s, "")
	}
	return strings.TrimSpace(s)
}

// Источники записи станции.
const (
	SrcSeed   = "seed"
	SrcWeb    = "web"
	SrcDriver = "driver"
)

// Candidate — станция из базы с источником записи.
type Candidate struct {
	Station
	Src string
}

// Match выбирает станцию среди кандидатов из зоны региона накладной (SPEC.md, 3.3).
// Координаты, введённые водителем, важнее списков брендов. Несколько — выбор по точному
// региону. Найдена, только если осталась ровно одна; иначе возвращается число оставшихся.
func Match(cands []Candidate, region int) (Candidate, int) {
	var driver []Candidate
	for _, c := range cands {
		if c.Src == SrcDriver {
			driver = append(driver, c)
		}
	}
	if len(driver) > 0 {
		cands = driver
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
