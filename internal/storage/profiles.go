package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"
)

var ErrNotFound = errors.New("not found")

type Metric struct {
	Source   string   `json:"source"`
	Label    string   `json:"label,omitempty"`
	Unit     string   `json:"unit,omitempty"`
	Digits   *int     `json:"digits,omitempty"`
	Hidden   bool     `json:"hidden,omitempty"`
	Kind     string   `json:"kind,omitempty"`
	OnLabel  string   `json:"on_label,omitempty"`
	OffLabel string   `json:"off_label,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
}

type Device struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Kind         string   `json:"kind"`
	Topics       []string `json:"topics"`
	Metrics      []Metric `json:"metrics"`
	CommandTopic string   `json:"command_topic"`
	CreatedAt    int64    `json:"created_at"`
	UpdatedAt    int64    `json:"updated_at"`
}

func (s *Store) Devices(ctx context.Context) ([]Device, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, kind, topics, metrics, command_topic, created_at, updated_at FROM devices ORDER BY name, id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Device{}
	for rows.Next() {
		d, err := scanDevice(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

type scanner interface{ Scan(...any) error }

func scanDevice(r scanner) (Device, error) {
	var d Device
	var topicsJSON, metricsJSON string
	if err := r.Scan(&d.ID, &d.Name, &d.Kind, &topicsJSON, &metricsJSON, &d.CommandTopic, &d.CreatedAt, &d.UpdatedAt); err != nil {
		return d, err
	}
	_ = json.Unmarshal([]byte(topicsJSON), &d.Topics)
	_ = json.Unmarshal([]byte(metricsJSON), &d.Metrics)
	if d.Topics == nil {
		d.Topics = []string{}
	}
	if d.Metrics == nil {
		d.Metrics = []Metric{}
	}
	return d, nil
}

func (s *Store) Device(ctx context.Context, id string) (Device, error) {
	d, err := scanDevice(s.db.QueryRowContext(ctx, `SELECT id, name, kind, topics, metrics, command_topic, created_at, updated_at FROM devices WHERE id=?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return d, ErrNotFound
	}
	return d, err
}

func (s *Store) SaveDevice(ctx context.Context, d *Device, create bool) error {
	if d.Topics == nil {
		d.Topics = []string{}
	}
	if d.Metrics == nil {
		d.Metrics = []Metric{}
	}
	tj, _ := json.Marshal(d.Topics)
	mj, _ := json.Marshal(d.Metrics)
	now := time.Now().UnixMilli()
	d.UpdatedAt = now
	if create {
		d.CreatedAt = now
		_, err := s.db.ExecContext(ctx, `INSERT INTO devices(id, name, kind, topics, metrics, command_topic, created_at, updated_at) VALUES(?,?,?,?,?,?,?,?)`,
			d.ID, d.Name, d.Kind, string(tj), string(mj), d.CommandTopic, d.CreatedAt, d.UpdatedAt)
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE devices SET name=?, kind=?, topics=?, metrics=?, command_topic=?, updated_at=? WHERE id=?`,
		d.Name, d.Kind, string(tj), string(mj), d.CommandTopic, d.UpdatedAt, d.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return s.db.QueryRowContext(ctx, `SELECT created_at FROM devices WHERE id=?`, d.ID).Scan(&d.CreatedAt)
}

func (s *Store) DeleteDevice(ctx context.Context, id string) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM devices WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

func (s *Store) Setting(ctx context.Context, key string) (string, bool, error) {
	var v string
	err := s.db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key=?`, key).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return "", false, nil
	}
	return v, err == nil, err
}

func (s *Store) SetSetting(ctx context.Context, key, value string) error {
	_, err := s.db.ExecContext(ctx, `INSERT INTO settings(key, value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, key, value)
	return err
}

type Rule struct {
	ID        int64   `json:"id"`
	Name      string  `json:"name"`
	Device    string  `json:"device"`
	Source    string  `json:"source"`
	Op        string  `json:"op"`
	Threshold float64 `json:"threshold"`
	Minutes   int     `json:"minutes"`
	Publish   bool    `json:"publish"`
	Enabled   bool    `json:"enabled"`
	CreatedAt int64   `json:"created_at"`
}

func (s *Store) Rules(ctx context.Context) ([]Rule, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, device, source, op, threshold, minutes, publish, enabled, created_at FROM rules ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rule{}
	for rows.Next() {
		var r Rule
		var pub, en int
		if err := rows.Scan(&r.ID, &r.Name, &r.Device, &r.Source, &r.Op, &r.Threshold, &r.Minutes, &pub, &en, &r.CreatedAt); err != nil {
			return nil, err
		}
		r.Publish, r.Enabled = pub == 1, en == 1
		out = append(out, r)
	}
	return out, rows.Err()
}

func (s *Store) SaveRule(ctx context.Context, r *Rule) error {
	if r.ID == 0 {
		r.CreatedAt = time.Now().UnixMilli()
		res, err := s.db.ExecContext(ctx, `INSERT INTO rules(name, device, source, op, threshold, minutes, publish, enabled, created_at) VALUES(?,?,?,?,?,?,?,?,?)`,
			r.Name, r.Device, r.Source, r.Op, r.Threshold, r.Minutes, boolInt(r.Publish), boolInt(r.Enabled), r.CreatedAt)
		if err != nil {
			return err
		}
		r.ID, err = res.LastInsertId()
		return err
	}
	res, err := s.db.ExecContext(ctx, `UPDATE rules SET name=?, device=?, source=?, op=?, threshold=?, minutes=?, publish=?, enabled=? WHERE id=?`,
		r.Name, r.Device, r.Source, r.Op, r.Threshold, r.Minutes, boolInt(r.Publish), boolInt(r.Enabled), r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return s.db.QueryRowContext(ctx, `SELECT created_at FROM rules WHERE id=?`, r.ID).Scan(&r.CreatedAt)
}

func (s *Store) DeleteRule(ctx context.Context, id int64) error {
	res, err := s.db.ExecContext(ctx, `DELETE FROM rules WHERE id=?`, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return ErrNotFound
	}
	return nil
}

type Event struct {
	ID      int64           `json:"id"`
	TS      int64           `json:"ts"`
	Kind    string          `json:"kind"`
	Level   string          `json:"level"`
	Source  string          `json:"source"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data,omitempty"`
}

func (s *Store) AddEvent(ctx context.Context, e *Event) error {
	if e.TS == 0 {
		e.TS = time.Now().UnixMilli()
	}
	var data any
	if len(e.Data) > 0 {
		data = string(e.Data)
	}
	res, err := s.db.ExecContext(ctx, `INSERT INTO events(ts, kind, level, source, message, data) VALUES(?,?,?,?,?,?)`,
		e.TS, e.Kind, e.Level, e.Source, e.Message, data)
	if err != nil {
		return err
	}
	e.ID, err = res.LastInsertId()
	return err
}

type EventQuery struct {
	Kinds   []string
	Level   string
	Search  string
	SinceID int64
	Offset  int
	Limit   int
}

func (s *Store) Events(ctx context.Context, q EventQuery) ([]Event, int64, error) {
	if q.Limit <= 0 || q.Limit > 500 {
		q.Limit = 50
	}
	if q.Offset < 0 {
		q.Offset = 0
	}
	where := "1=1"
	var args []any
	if len(q.Kinds) > 0 {
		where += " AND kind IN (?" + repeat(",?", len(q.Kinds)-1) + ")"
		for _, k := range q.Kinds {
			args = append(args, k)
		}
	}
	if q.Level != "" {
		where += " AND level = ?"
		args = append(args, q.Level)
	}
	if q.Search != "" {
		where += " AND (instr(lower(message), lower(?)) > 0 OR instr(lower(source), lower(?)) > 0)"
		args = append(args, q.Search, q.Search)
	}
	if q.SinceID > 0 {
		where += " AND id > ?"
		args = append(args, q.SinceID)
	}
	var total int64
	if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM events WHERE `+where, args...).Scan(&total); err != nil {
		return nil, 0, err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT id, ts, kind, level, source, message, data FROM events WHERE `+where+` ORDER BY id DESC LIMIT ? OFFSET ?`,
		append(args, q.Limit, q.Offset)...)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		var data sql.NullString
		if err := rows.Scan(&e.ID, &e.TS, &e.Kind, &e.Level, &e.Source, &e.Message, &data); err != nil {
			return nil, 0, err
		}
		if data.Valid && data.String != "" {
			e.Data = json.RawMessage(data.String)
		}
		out = append(out, e)
	}
	return out, total, rows.Err()
}

func (s *Store) PurgeEvents(ctx context.Context, keep int) error {
	_, err := s.db.ExecContext(ctx, `DELETE FROM events WHERE id <= (SELECT id FROM events ORDER BY id DESC LIMIT 1 OFFSET ?)`, keep)
	return err
}

func repeat(s string, n int) string {
	out := ""
	for i := 0; i < n; i++ {
		out += s
	}
	return out
}

type RawRow struct {
	TS       int64
	Payload  []byte
	Value    *float64
	ClientID string
}

func (s *Store) RawRange(ctx context.Context, topic string, from, to time.Time, limit int, fn func(RawRow) error) error {
	if limit <= 0 || limit > 1000000 {
		limit = 100000
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ts, payload, value, COALESCE(client_id,'') FROM messages WHERE topic = ? AND ts >= ? AND ts <= ? ORDER BY ts, id LIMIT ?`,
		topic, from.UnixMilli(), to.UnixMilli(), limit)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var r RawRow
		var v sql.NullFloat64
		if err := rows.Scan(&r.TS, &r.Payload, &v, &r.ClientID); err != nil {
			return err
		}
		if v.Valid {
			x := v.Float64
			r.Value = &x
		}
		if err := fn(r); err != nil {
			return err
		}
	}
	return rows.Err()
}

func (s *Store) TopicsSince(ctx context.Context, since time.Time) ([]TopicInfo, error) {
	all, err := s.Topics(ctx)
	if err != nil {
		return nil, err
	}
	out := all[:0]
	ms := since.UnixMilli()
	for _, t := range all {
		if t.LastTS >= ms {
			out = append(out, t)
		}
	}
	return out, nil
}
