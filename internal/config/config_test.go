package config

import (
	"maps"
	"strings"
	"testing"

	"aquaroutes/internal/geo"
)

func env(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

var ok = map[string]string{
	"DEPOT":                "55.477931, 37.729563",
	"TRUCK_WEIGHT_T":       "10",
	"ALLMAPS_URL":          "http://all-maps:8787/",
	"ALLMAPS_TOKEN":        "secret",
	"ALLMAPS_TRANSPORT":    "http",
	"TELEGRAM_TOKEN":       "123:abc",
	"TELEGRAM_ALLOWED_IDS": "42, 43",
	"DB_PATH":              "/data/aquaroutes.db",
}

func TestLoad(t *testing.T) {
	c, err := Load(env(ok))
	if err != nil {
		t.Fatal(err)
	}
	if c.Depot != (geo.Point{Lat: 55.477931, Lon: 37.729563}) || c.TruckT != 10 || c.AllMaps.URL != "http://all-maps:8787" ||
		c.AllMaps.Token != "secret" || c.Telegram.Token != "123:abc" || len(c.Telegram.Allowed) != 2 || c.Telegram.Allowed[1] != 43 ||
		c.DBPath != "/data/aquaroutes.db" {
		t.Fatalf("конфиг %+v", c)
	}

	_, err = Load(env(map[string]string{}))
	for _, k := range []string{"DEPOT", "TRUCK_WEIGHT_T", "ALLMAPS_URL", "ALLMAPS_TOKEN", "ALLMAPS_TRANSPORT", "TELEGRAM_TOKEN", "TELEGRAM_ALLOWED_IDS", "DB_PATH"} {
		if err == nil || !strings.Contains(err.Error(), k+" не задан") {
			t.Errorf("пустой конфиг: нет ошибки про %s", k)
		}
	}

	for name, tc := range map[string]struct{ key, val, want string }{
		"депо":      {"DEPOT", "Домодедово", "DEPOT: нужны координаты"},
		"грузовик":  {"TRUCK_WEIGHT_T", "-1", "TRUCK_WEIGHT_T"},
		"адрес":     {"ALLMAPS_URL", "all-maps:8787", "ALLMAPS_URL: нужен адрес"},
		"транспорт": {"ALLMAPS_TRANSPORT", "mcp", `ALLMAPS_TRANSPORT: "mcp" не поддерживается`},
		"ID":        {"TELEGRAM_ALLOWED_IDS", "42, @driver", `"@driver" — не Telegram ID`},
	} {
		m := maps.Clone(ok)
		m[tc.key] = tc.val
		if _, err := Load(env(m)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: ошибка %v, ожидалась %q", name, err, tc.want)
		}
	}
}
