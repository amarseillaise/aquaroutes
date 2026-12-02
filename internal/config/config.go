// Package config reads the aquaroutes configuration from environment variables (.env, SPEC.md section 8).
package config

import (
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"

	"aquaroutes/internal/geo"
)

type Config struct {
	Depot    geo.Point // start and end of the route
	TruckT   float64   // truck weight, t
	AllMaps  AllMaps
	Telegram Telegram
	DBPath   string
}

type AllMaps struct {
	URL       string // base URL, e.g. http://all-maps:8787
	Token     string // Bearer token: the same as MAPS_MCP_HTTP_TOKEN of all-maps
	Transport string // http only; mcp later
}

type Telegram struct {
	Token   string
	Allowed []int64 // Telegram IDs allowed to use the bot
}

// Load builds the config and returns all errors at once, so .env can be fixed in one go.
func Load(getenv func(string) string) (Config, error) {
	var errs []error
	required := func(key string) string {
		v := strings.TrimSpace(getenv(key))
		if v == "" {
			errs = append(errs, fmt.Errorf("%s не задан", key))
		}
		return v
	}
	var c Config
	if v := required("DEPOT"); v != "" {
		p, err := geo.Parse(v)
		if err != nil {
			errs = append(errs, fmt.Errorf("DEPOT: %v", err))
		}
		c.Depot = p
	}
	if v := required("TRUCK_WEIGHT_T"); v != "" {
		t, err := strconv.ParseFloat(v, 64)
		if err != nil || t <= 0 || t > 100 {
			errs = append(errs, fmt.Errorf("TRUCK_WEIGHT_T: нужна масса в тоннах больше 0, задано %q", v))
		}
		c.TruckT = t
	}
	c.AllMaps = AllMaps{
		URL:       strings.TrimRight(required("ALLMAPS_URL"), "/"),
		Token:     required("ALLMAPS_TOKEN"),
		Transport: required("ALLMAPS_TRANSPORT"),
	}
	if raw := c.AllMaps.URL; raw != "" {
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			errs = append(errs, fmt.Errorf("ALLMAPS_URL: нужен адрес вида http://host:port, задано %q", raw))
		}
	}
	if t := c.AllMaps.Transport; t != "" && t != "http" {
		errs = append(errs, fmt.Errorf("ALLMAPS_TRANSPORT: %q не поддерживается, в MVP только http", t))
	}
	c.Telegram.Token = required("TELEGRAM_TOKEN")
	if v := required("TELEGRAM_ALLOWED_IDS"); v != "" {
		for _, s := range strings.Split(v, ",") {
			id, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
			if err != nil {
				errs = append(errs, fmt.Errorf("TELEGRAM_ALLOWED_IDS: %q — не Telegram ID", strings.TrimSpace(s)))
				continue
			}
			c.Telegram.Allowed = append(c.Telegram.Allowed, id)
		}
	}
	c.DBPath = required("DB_PATH")
	return c, errors.Join(errs...)
}
