// Package aquaroutes holds the seed data embedded into the binary (SPEC.md, section 7.1).
package aquaroutes

import (
	"context"
	"embed"
	"encoding/json"

	"aquaroutes/internal/station"
	"aquaroutes/internal/store"
)

// seed is data/seed without raw/: stations, regions, manual points.
//
//go:embed data/seed/stations.json data/seed/regions.json data/seed/manual-points.json
var seed embed.FS

// Regions returns the directory of Russian subjects.
func Regions() (*station.Regions, error) {
	b, err := seed.ReadFile("data/seed/regions.json")
	if err != nil {
		return nil, err
	}
	return station.LoadRegions(b)
}

// LoadSeed loads the seed data into an empty database; true means it did.
func LoadSeed(ctx context.Context, st *store.Store) (bool, error) {
	var stations struct{ Stations []station.Station }
	var manual struct {
		Points []struct {
			Recipient, Addr string
			Lat, Lon        float64
		}
	}
	for path, v := range map[string]any{"data/seed/stations.json": &stations, "data/seed/manual-points.json": &manual} {
		b, err := seed.ReadFile(path)
		if err != nil {
			return false, err
		}
		if err := json.Unmarshal(b, v); err != nil {
			return false, err
		}
	}
	ms := make([]store.Manual, len(manual.Points))
	for i, p := range manual.Points {
		ms[i] = store.Manual{AddrKey: station.AddrKey(p.Addr), Addr: p.Addr, Recipient: p.Recipient, Lat: p.Lat, Lon: p.Lon, Src: station.SrcSeed}
	}
	return st.SeedIfEmpty(ctx, stations.Stations, ms)
}
