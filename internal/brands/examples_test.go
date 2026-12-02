//go:build examples

// Adapters against the raw brand API responses of 2026-11-30 in data/seed/raw/ (local, not in git):
// go test -tags examples ./internal/brands
package brands

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"testing"

	"aquaroutes/internal/station"
)

// On the raw API responses of 2026-11-30 each adapter yields exactly the stations
// of its brand from the seed data (SPEC.md, 7.1).
func TestNormalizeMatchesSeed(t *testing.T) {
	rb, err := os.ReadFile("../../data/seed/regions.json")
	if err != nil {
		t.Fatal(err)
	}
	regions, err := station.LoadRegions(rb)
	if err != nil {
		t.Fatal(err)
	}
	sb, err := os.ReadFile("../../data/seed/stations.json")
	if err != nil {
		t.Fatal(err)
	}
	var seed struct{ Stations []station.Station }
	if err := json.Unmarshal(sb, &seed); err != nil {
		t.Fatal(err)
	}
	key := func(s station.Station) string { return fmt.Sprintf("%+v", s) }
	for _, src := range All() {
		t.Run(src.Brand, func(t *testing.T) {
			raw, err := os.ReadFile("../../data/seed/raw/" + src.Brand + "-2026-11-30.json")
			if err != nil {
				t.Fatal(err)
			}
			got, err := src.Normalize(raw, regions)
			if err != nil {
				t.Fatal(err)
			}
			var want []string
			for _, s := range seed.Stations {
				if s.Brand == src.Brand {
					want = append(want, key(s))
				}
			}
			var have []string
			for _, s := range got {
				have = append(have, key(s))
			}
			sort.Strings(want)
			sort.Strings(have)
			if len(have) != len(want) {
				t.Fatalf("станций %d, в стартовых данных %d", len(have), len(want))
			}
			for i := range want {
				if have[i] != want[i] {
					t.Fatalf("первое расхождение:\nадаптер %s\nстарт    %s", have[i], want[i])
				}
			}
		})
	}
}
