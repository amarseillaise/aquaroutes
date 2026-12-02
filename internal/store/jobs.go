package store

import (
	"context"
	"database/sql"
	"errors"
	"time"
)

type Job struct {
	ID                   int64
	Owner, Status        string
	Fingerprint          string // ключ кэша (SPEC.md, раздел 6)
	Doc, Result          string // JSON ядра: шапка накладной, результат
	TaskID, Error        string
	CreatedAt, UpdatedAt time.Time
}

// Point — точка задания.
type Point struct {
	Seq                                int
	Recipient, Address, Phone, Comment string
	Brand                              string // пусто — точка без бренда
	Region                             int
	Num, AddrKey                       string
	State                              string
	Lat, Lon                           float64
	Reason                             string // почему не найдена
}

const jobCols = `id, owner, status, fingerprint, doc, result, task_id, error, created_at, updated_at`

func scanJob(row interface{ Scan(...any) error }) (*Job, error) {
	var j Job
	var created, updated string
	err := row.Scan(&j.ID, &j.Owner, &j.Status, &j.Fingerprint, &j.Doc, &j.Result, &j.TaskID, &j.Error, &created, &updated)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	j.CreatedAt, _ = time.Parse(time.RFC3339, created)
	j.UpdatedAt, _ = time.Parse(time.RFC3339, updated)
	return &j, nil
}

func (s *Store) CreateJob(ctx context.Context, j Job, pts []Point) (int64, error) {
	var id int64
	err := s.tx(ctx, func(tx *sql.Tx) error {
		t := now()
		res, err := tx.ExecContext(ctx, `INSERT INTO jobs (owner, status, fingerprint, doc, error, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?)`, j.Owner, j.Status, j.Fingerprint, j.Doc, j.Error, t, t)
		if err != nil {
			return err
		}
		if id, err = res.LastInsertId(); err != nil {
			return err
		}
		for _, p := range pts {
			if _, err := tx.ExecContext(ctx, `INSERT INTO job_points VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				id, p.Seq, p.Recipient, p.Address, p.Phone, p.Comment, p.Brand, p.Region, p.Num, p.AddrKey,
				p.State, p.Lat, p.Lon, p.Reason); err != nil {
				return err
			}
		}
		return nil
	})
	return id, err
}

// Job — задание и его точки по порядку; nil — нет такого.
func (s *Store) Job(ctx context.Context, id int64) (*Job, []Point, error) {
	j, err := scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE id = ?`, id))
	if j == nil || err != nil {
		return nil, nil, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT seq, recipient, address, phone, comment, brand, region, num, addr_key,
		state, lat, lon, reason FROM job_points WHERE job_id = ? ORDER BY seq`, id)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var pts []Point
	for rows.Next() {
		var p Point
		if err := rows.Scan(&p.Seq, &p.Recipient, &p.Address, &p.Phone, &p.Comment, &p.Brand, &p.Region, &p.Num,
			&p.AddrKey, &p.State, &p.Lat, &p.Lon, &p.Reason); err != nil {
			return nil, nil, err
		}
		pts = append(pts, p)
	}
	return j, pts, rows.Err()
}

func (s *Store) UpdatePoint(ctx context.Context, jobID int64, p Point) error {
	_, err := s.db.ExecContext(ctx, `UPDATE job_points SET state = ?, lat = ?, lon = ?, reason = ? WHERE job_id = ? AND seq = ?`,
		p.State, p.Lat, p.Lon, p.Reason, jobID, p.Seq)
	return err
}

// SetStatus меняет статус; errText — причина для failed.
func (s *Store) SetStatus(ctx context.Context, id int64, status, errText string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status = ?, error = ?, updated_at = ? WHERE id = ?`, status, errText, now(), id)
	return err
}

func (s *Store) SetTask(ctx context.Context, id int64, taskID string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET task_id = ?, updated_at = ? WHERE id = ?`, taskID, now(), id)
	return err
}

func (s *Store) Finish(ctx context.Context, id int64, result string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status = 'done', result = ?, error = '', updated_at = ? WHERE id = ?`, result, now(), id)
	return err
}

// LastDone — последнее завершённое задание с этим ключом; nil — нет.
func (s *Store) LastDone(ctx context.Context, fingerprint string) (*Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE fingerprint = ? AND status = 'done'
		ORDER BY id DESC LIMIT 1`, fingerprint))
}

// Waiting — последнее задание владельца, ждущее ответа; nil — нет.
func (s *Store) Waiting(ctx context.Context, owner string) (*Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE owner = ? AND status = 'needs_input'
		ORDER BY id DESC LIMIT 1`, owner))
}

// NextRunning — самое старое задание в работе; nil — нет.
func (s *Store) NextRunning(ctx context.Context) (*Job, error) {
	return scanJob(s.db.QueryRowContext(ctx, `SELECT `+jobCols+` FROM jobs WHERE status = 'running' ORDER BY id LIMIT 1`))
}

// FailWaiting закрывает ждущие ответа задания владельца с причиной.
func (s *Store) FailWaiting(ctx context.Context, owner, reason string) error {
	_, err := s.db.ExecContext(ctx, `UPDATE jobs SET status = 'failed', error = ?, updated_at = ? WHERE owner = ? AND status = 'needs_input'`,
		reason, now(), owner)
	return err
}
