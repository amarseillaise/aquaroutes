// Package store keeps stations, manual points and jobs in SQLite (SPEC.md, section 7.3).
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"aquaroutes/internal/geo"
	"aquaroutes/internal/station"
)

// schemaVersion is kept in PRAGMA user_version. There are no migrations: a database of another
// version is an explicit error, and the database is deleted (README, section Database).
const schemaVersion = 1

const schema = `
CREATE TABLE stations (
	brand TEXT NOT NULL, region INTEGER NOT NULL, num TEXT NOT NULL,
	lat REAL NOT NULL, lon REAL NOT NULL, addr TEXT NOT NULL, ext_id TEXT NOT NULL,
	src TEXT NOT NULL CHECK (src IN ('seed', 'web', 'driver', 'geocoder')), updated_at TEXT NOT NULL
);
CREATE INDEX stations_key ON stations (brand, num, region);
CREATE TABLE manual_points (
	addr_key TEXT PRIMARY KEY, addr TEXT NOT NULL, recipient TEXT NOT NULL,
	lat REAL NOT NULL, lon REAL NOT NULL,
	src TEXT NOT NULL CHECK (src IN ('seed', 'driver', 'geocoder')), created_at TEXT NOT NULL
);
CREATE TABLE jobs (
	id INTEGER PRIMARY KEY, owner TEXT NOT NULL, status TEXT NOT NULL, fingerprint TEXT NOT NULL,
	doc TEXT NOT NULL, task_id TEXT NOT NULL DEFAULT '', result TEXT NOT NULL DEFAULT '', error TEXT NOT NULL DEFAULT '',
	created_at TEXT NOT NULL, updated_at TEXT NOT NULL
);
CREATE INDEX jobs_fingerprint ON jobs (fingerprint, status);
CREATE INDEX jobs_owner ON jobs (owner, status);
CREATE TABLE job_points (
	job_id INTEGER NOT NULL REFERENCES jobs (id), seq INTEGER NOT NULL,
	recipient TEXT NOT NULL, address TEXT NOT NULL, phone TEXT NOT NULL, comment TEXT NOT NULL,
	brand TEXT NOT NULL, region INTEGER NOT NULL, num TEXT NOT NULL, addr_key TEXT NOT NULL,
	state TEXT NOT NULL CHECK (state IN ('resolved', 'pending', 'skipped')),
	lat REAL NOT NULL, lon REAL NOT NULL, reason TEXT NOT NULL,
	PRIMARY KEY (job_id, seq)
);
`

// Job statuses (SPEC.md, section 6).
const (
	NeedsInput = "needs_input"
	Running    = "running"
	Done       = "done"
	Failed     = "failed"
)

// Job point states.
const (
	Resolved = "resolved"
	Pending  = "pending"
	Skipped  = "skipped"
)

type Store struct{ db *sql.DB }

func Open(ctx context.Context, path string) (*Store, error) {
	db, err := sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1) // SQLite: a single writer, no lock contention
	if err := initSchema(ctx, db); err != nil {
		db.Close()
		return nil, fmt.Errorf("база %s: %w", path, err)
	}
	return &Store{db}, nil
}

// initSchema creates the schema in an empty database and checks the version of an existing one.
func initSchema(ctx context.Context, db *sql.DB) error {
	var version, tables int
	if err := db.QueryRowContext(ctx, `PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	if err := db.QueryRowContext(ctx, `SELECT count(*) FROM sqlite_master`).Scan(&tables); err != nil {
		return err
	}
	switch {
	case tables == 0:
		_, err := db.ExecContext(ctx, schema+fmt.Sprintf("PRAGMA user_version = %d;", schemaVersion))
		return err
	case version != schemaVersion:
		return fmt.Errorf("схема версии %d, а нужна %d: удалите базу (README, раздел Database)", version, schemaVersion)
	}
	return nil
}

func (s *Store) Close() error { return s.db.Close() }

func now() string { return time.Now().UTC().Format(time.RFC3339) }

func (s *Store) tx(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	if err := fn(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

// Manual is an unbranded point in the manual points.
type Manual struct {
	AddrKey, Addr, Recipient string
	Lat, Lon                 float64
	Src                      string // seed | driver
}

// SeedIfEmpty loads the seed data into an empty database; true means it did.
func (s *Store) SeedIfEmpty(ctx context.Context, stations []station.Station, manual []Manual) (bool, error) {
	var n int
	if err := s.db.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM stations) + (SELECT count(*) FROM manual_points)`).Scan(&n); err != nil {
		return false, err
	}
	if n > 0 {
		return false, nil
	}
	return true, s.tx(ctx, func(tx *sql.Tx) error {
		if err := insertStations(ctx, tx, stations, station.SrcSeed); err != nil {
			return err
		}
		for _, m := range manual {
			if _, err := tx.ExecContext(ctx, `INSERT INTO manual_points VALUES (?, ?, ?, ?, ?, ?, ?)`,
				m.AddrKey, m.Addr, m.Recipient, m.Lat, m.Lon, m.Src, now()); err != nil {
				return err
			}
		}
		return nil
	})
}

func insertStations(ctx context.Context, tx *sql.Tx, list []station.Station, src string) error {
	stmt, err := tx.PrepareContext(ctx, `INSERT INTO stations VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmt.Close()
	t := now()
	for _, st := range list {
		if _, err := stmt.ExecContext(ctx, st.Brand, st.Region, st.Num, st.Lat, st.Lon, st.Addr, st.ExtID, src, t); err != nil {
			return err
		}
	}
	return nil
}

// Stations returns the brand's stations with the number in the regions of the zone.
func (s *Store) Stations(ctx context.Context, brand, num string, regions []int) ([]station.Candidate, error) {
	args := []any{brand, num}
	marks := make([]string, len(regions))
	for i, r := range regions {
		marks[i] = "?"
		args = append(args, r)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT brand, region, num, lat, lon, addr, ext_id, src FROM stations
		WHERE brand = ? AND num = ? AND region IN (`+strings.Join(marks, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []station.Candidate
	for rows.Next() {
		var c station.Candidate
		if err := rows.Scan(&c.Brand, &c.Region, &c.Num, &c.Lat, &c.Lon, &c.Addr, &c.ExtID, &c.Src); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// ReplaceBrand replaces the brand list with a fresh one; records of the driver and the geocoder stay.
func (s *Store) ReplaceBrand(ctx context.Context, brand string, list []station.Station) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM stations WHERE brand = ? AND src IN ('seed', 'web')`, brand); err != nil {
			return err
		}
		return insertStations(ctx, tx, list, station.SrcWeb)
	})
}

// SaveStation saves station coordinates from the driver or the geocoder (src), replacing
// the previous ones from the same source.
func (s *Store) SaveStation(ctx context.Context, src, brand string, region int, num, addr string, p geo.Point) error {
	return s.tx(ctx, func(tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM stations WHERE brand = ? AND region = ? AND num = ? AND src = ?`, brand, region, num, src); err != nil {
			return err
		}
		return insertStations(ctx, tx, []station.Station{{Brand: brand, Region: region, Num: num, Lat: p.Lat, Lon: p.Lon, Addr: addr}}, src)
	})
}

// Manual returns the manual point for an address key, or nil.
func (s *Store) Manual(ctx context.Context, key string) (*Manual, error) {
	var m Manual
	err := s.db.QueryRowContext(ctx, `SELECT addr_key, addr, recipient, lat, lon, src FROM manual_points WHERE addr_key = ?`, key).
		Scan(&m.AddrKey, &m.Addr, &m.Recipient, &m.Lat, &m.Lon, &m.Src)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &m, err
}

func (s *Store) SaveManual(ctx context.Context, m Manual) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO manual_points VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT (addr_key) DO UPDATE SET addr = excluded.addr, recipient = excluded.recipient,
		lat = excluded.lat, lon = excluded.lon, src = excluded.src, created_at = excluded.created_at`,
		m.AddrKey, m.Addr, m.Recipient, m.Lat, m.Lon, m.Src, now())
	return err
}
