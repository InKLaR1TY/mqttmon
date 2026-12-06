// Package storage keeps telemetry history, topic statistics, retained
// messages and user accounts in an embedded SQLite database.
package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode/utf8"

	_ "modernc.org/sqlite" // pure Go SQLite driver, no CGO needed

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/ingest"
	"github.com/InKLaR1TY/mqttmon/internal/topics"
)

const schema = `
CREATE TABLE IF NOT EXISTS messages (
	id        INTEGER PRIMARY KEY,
	ts        INTEGER NOT NULL,          -- unix milliseconds
	topic     TEXT    NOT NULL,
	payload   BLOB,
	value     REAL,                      -- numeric value parsed from payload, if any
	qos       INTEGER NOT NULL DEFAULT 0,
	retain    INTEGER NOT NULL DEFAULT 0,
	client_id TEXT
);
CREATE INDEX IF NOT EXISTS idx_messages_topic_ts ON messages(topic, ts);
CREATE INDEX IF NOT EXISTS idx_messages_ts ON messages(ts);
CREATE TABLE IF NOT EXISTS topics (
	topic        TEXT PRIMARY KEY,
	first_ts     INTEGER NOT NULL,
	last_ts      INTEGER NOT NULL,
	count        INTEGER NOT NULL,
	last_payload BLOB,
	last_value   REAL,
	unit         TEXT,
	last_client  TEXT
);
CREATE TABLE IF NOT EXISTS retained (
	topic   TEXT PRIMARY KEY,
	payload BLOB NOT NULL,
	qos     INTEGER NOT NULL,
	ts      INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS users (
	username      TEXT PRIMARY KEY,
	password_hash TEXT NOT NULL,
	role          TEXT NOT NULL,
	acl           TEXT NOT NULL,
	created_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS devices (
	id            TEXT PRIMARY KEY,
	name          TEXT NOT NULL,
	kind          TEXT NOT NULL DEFAULT '',
	topics        TEXT NOT NULL DEFAULT '[]',
	metrics       TEXT NOT NULL DEFAULT '[]',
	command_topic TEXT NOT NULL DEFAULT '',
	created_at    INTEGER NOT NULL,
	updated_at    INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS settings (
	key   TEXT PRIMARY KEY,
	value TEXT NOT NULL
);
CREATE TABLE IF NOT EXISTS rules (
	id         INTEGER PRIMARY KEY,
	name       TEXT NOT NULL,
	device     TEXT NOT NULL DEFAULT '',
	source     TEXT NOT NULL,
	op         TEXT NOT NULL,
	threshold  REAL NOT NULL DEFAULT 0,
	minutes    INTEGER NOT NULL DEFAULT 0,
	publish    INTEGER NOT NULL DEFAULT 0,
	enabled    INTEGER NOT NULL DEFAULT 1,
	created_at INTEGER NOT NULL
);
CREATE TABLE IF NOT EXISTS events (
	id      INTEGER PRIMARY KEY,
	ts      INTEGER NOT NULL,
	kind    TEXT NOT NULL,
	level   TEXT NOT NULL,
	source  TEXT NOT NULL DEFAULT '',
	message TEXT NOT NULL,
	data    TEXT
);
CREATE INDEX IF NOT EXISTS idx_events_ts ON events(ts);
`

// Record is one stored message.
type Record struct {
	Time     time.Time
	Topic    string
	Payload  []byte
	QoS      byte
	Retain   bool
	ClientID string
}

// Options configure the store.
type Options struct {
	Path          string
	Retention     time.Duration // delete messages older than this; 0 = keep forever
	Filters       []string      // only topics matching one of these are stored
	MaxPayload    int           // payload bytes kept per message
	QueueSize     int
	FlushInterval time.Duration
}

// Store is the SQLite backed storage.
type Store struct {
	db   *sql.DB
	opts Options
	log  *slog.Logger

	ops     chan op
	quit    chan struct{}
	wg      sync.WaitGroup
	dropped atomic.Uint64
	written atomic.Uint64

	// Retained changes are coalesced per topic (latest wins) and written by
	// the writer goroutine; SetRetained never blocks the broker.
	retMu      sync.Mutex
	retPending map[string]*retainedOp

	countMu    sync.Mutex
	countAt    time.Time
	countValue int64
}

type op struct {
	rec *Record
}

type topicAgg struct {
	first, last int64
	count       int64
	payload     []byte
	value, unit any
	client      string
}

type retainedOp struct {
	topic   string
	payload []byte // nil = delete
	qos     byte
	ts      time.Time
}

// Open opens (creating if needed) the database and starts the writer.
func Open(opts Options, log *slog.Logger) (*Store, error) {
	if opts.QueueSize <= 0 {
		opts.QueueSize = 50000
	}
	if opts.FlushInterval <= 0 {
		opts.FlushInterval = 250 * time.Millisecond
	}
	if opts.MaxPayload <= 0 {
		opts.MaxPayload = 4096
	}
	dsn := "file:" + opts.Path + "?_pragma=busy_timeout(10000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(4)
	if _, err := db.Exec(schema); err != nil {
		db.Close()
		return nil, fmt.Errorf("init schema: %w", err)
	}
	if opts.Path != ":memory:" {
		_ = os.Chmod(opts.Path, 0o600)
	}
	s := &Store{db: db, opts: opts, log: log, ops: make(chan op, opts.QueueSize), quit: make(chan struct{}),
		retPending: map[string]*retainedOp{}}
	s.wg.Add(2)
	go s.writer()
	go s.retentionLoop()
	return s, nil
}

// Close flushes pending writes and closes the database.
func (s *Store) Close() error {
	close(s.quit)
	s.wg.Wait()
	return s.db.Close()
}

// Wanted reports whether messages on topic are stored.
func (s *Store) Wanted(topic string) bool {
	for _, f := range s.opts.Filters {
		if topics.Match(f, topic) {
			return true
		}
	}
	return false
}

// Add queues a message for storage without blocking; if the queue is full
// the message is counted as dropped.
func (s *Store) Add(r *Record) {
	if !s.Wanted(r.Topic) {
		return
	}
	select {
	case s.ops <- op{rec: r}:
	default:
		s.dropped.Add(1)
	}
}

// SetRetained persists (payload != nil) or deletes a retained message. It
// only records the latest state of the topic; the writer flushes it within
// one flush interval. Safe to call with broker locks held.
func (s *Store) SetRetained(topic string, payload []byte, qos byte, ts time.Time) {
	s.retMu.Lock()
	s.retPending[topic] = &retainedOp{topic: topic, payload: payload, qos: qos, ts: ts}
	s.retMu.Unlock()
}

func (s *Store) takeRetained() []*retainedOp {
	s.retMu.Lock()
	defer s.retMu.Unlock()
	if len(s.retPending) == 0 {
		return nil
	}
	out := make([]*retainedOp, 0, len(s.retPending))
	for _, o := range s.retPending {
		out = append(out, o)
	}
	s.retPending = map[string]*retainedOp{}
	return out
}

func (s *Store) writer() {
	defer s.wg.Done()
	tick := time.NewTicker(s.opts.FlushInterval)
	defer tick.Stop()
	batch := make([]op, 0, 1024)
	for {
		select {
		case o := <-s.ops:
			batch = append(batch, o)
			if len(batch) >= 2000 {
				s.flush(batch)
				batch = batch[:0]
			}
		case <-tick.C:
			s.flush(batch)
			batch = batch[:0]
		case <-s.quit:
		drain:
			for {
				select {
				case o := <-s.ops:
					batch = append(batch, o)
				default:
					break drain
				}
			}
			s.flush(batch)
			return
		}
	}
}

func (s *Store) flush(batch []op) {
	ret := s.takeRetained()
	if len(batch) == 0 && len(ret) == 0 {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		s.log.Error("storage: begin", "err", err)
		return
	}
	defer tx.Rollback()
	insMsg, err := tx.Prepare(`INSERT INTO messages(ts, topic, payload, value, qos, retain, client_id) VALUES(?,?,?,?,?,?,?)`)
	if err != nil {
		s.log.Error("storage: prepare", "err", err)
		return
	}
	defer insMsg.Close()
	upTopic, err := tx.Prepare(`INSERT INTO topics(topic, first_ts, last_ts, count, last_payload, last_value, unit, last_client)
		VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(topic) DO UPDATE SET last_ts=excluded.last_ts, count=count+excluded.count, last_payload=excluded.last_payload,
		last_value=excluded.last_value, unit=COALESCE(excluded.unit, topics.unit), last_client=excluded.last_client`)
	if err != nil {
		s.log.Error("storage: prepare", "err", err)
		return
	}
	defer upTopic.Close()
	for _, ro := range ret {
		if ro.payload == nil {
			_, err = tx.Exec(`DELETE FROM retained WHERE topic=?`, ro.topic)
		} else {
			_, err = tx.Exec(`INSERT INTO retained(topic, payload, qos, ts) VALUES(?,?,?,?)
				ON CONFLICT(topic) DO UPDATE SET payload=excluded.payload, qos=excluded.qos, ts=excluded.ts`,
				ro.topic, ro.payload, ro.qos, ro.ts.UnixMilli())
		}
		if err != nil {
			s.log.Error("storage: retained", "err", err)
		}
	}
	n := 0
	aggs := map[string]*topicAgg{}
	var order []string
	touch := func(topic string, ts int64, payload []byte, value, unit any, client string) {
		a := aggs[topic]
		if a == nil {
			a = &topicAgg{first: ts}
			aggs[topic] = a
			order = append(order, topic)
		}
		a.last, a.payload, a.value, a.client = ts, payload, value, client
		a.count++
		if unit != nil {
			a.unit = unit
		}
	}
	for _, o := range batch {
		{
			r := o.rec
			payload := r.Payload
			if len(payload) > s.opts.MaxPayload {
				payload = payload[:s.opts.MaxPayload]
			}
			res := ingest.Parse(r.Topic, r.Payload)
			var value, unitArg any
			if res.HasValue {
				value = res.Value
			}
			if res.Unit != "" {
				unitArg = res.Unit
			}
			ts := r.Time.UnixMilli()
			if _, err := insMsg.Exec(ts, r.Topic, payload, value, r.QoS, boolInt(r.Retain), r.ClientID); err != nil {
				s.log.Error("storage: insert", "err", err)
				continue
			}
			touch(r.Topic, ts, payload, value, unitArg, r.ClientID)
			for _, f := range res.Fields {
				dt := ingest.DerivedTopic(r.Topic, f.Path)
				fp := []byte(ingest.FieldPayload(f))
				var fu any
				if f.Unit != "" {
					fu = f.Unit
				}
				if _, err := insMsg.Exec(ts, dt, fp, f.Value, r.QoS, boolInt(r.Retain), r.ClientID); err != nil {
					s.log.Error("storage: insert field", "err", err)
					continue
				}
				touch(dt, ts, fp, f.Value, fu, r.ClientID)
			}
			n++
		}
	}
	for _, t := range order {
		a := aggs[t]
		if _, err := upTopic.Exec(t, a.first, a.last, a.count, a.payload, a.value, a.unit, a.client); err != nil {
			s.log.Error("storage: topic upsert", "err", err)
		}
	}
	if err := tx.Commit(); err != nil {
		s.log.Error("storage: commit", "err", err)
		return
	}
	s.written.Add(uint64(n))
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (s *Store) retentionLoop() {
	defer s.wg.Done()
	if s.opts.Retention <= 0 {
		<-s.quit
		return
	}
	tick := time.NewTicker(10 * time.Minute)
	defer tick.Stop()
	s.purge()
	for {
		select {
		case <-s.quit:
			return
		case <-tick.C:
			s.purge()
		}
	}
}

func (s *Store) purge() {
	cutoff := time.Now().Add(-s.opts.Retention).UnixMilli()
	var total int64
	for {
		res, err := s.db.Exec(`DELETE FROM messages WHERE id IN (SELECT id FROM messages WHERE ts < ? LIMIT 5000)`, cutoff)
		if err != nil {
			s.log.Error("storage: retention purge", "err", err)
			return
		}
		n, _ := res.RowsAffected()
		total += n
		if n < 5000 {
			break
		}
		select {
		case <-s.quit:
			return
		case <-time.After(50 * time.Millisecond): // let the writer in
		}
	}
	// Topics with no messages left in the retention window disappear from
	// the topic list too.
	if res, err := s.db.Exec(`DELETE FROM topics WHERE last_ts < ?`, cutoff); err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			s.log.Info("storage: stale topics removed", "count", n)
		}
	}
	if total > 0 {
		s.log.Info("storage: retention purge", "deleted", total)
	}
}

// ---------------------------------------------------------------- value extraction

// ExtractValue finds a numeric value in a payload. Supported forms:
// a plain number ("23.5"), a boolean word (true/false, on/off, open/closed,
// 1 or 0 for true/false), or a JSON object with a numeric or boolean "value"
// field and an optional "unit" field: {"value": 23.5, "unit": "°C"}.
func ExtractValue(payload []byte) (float64, bool, string) {
	if len(payload) == 0 || len(payload) > 4096 {
		return 0, false, ""
	}
	str := strings.TrimSpace(string(payload))
	if len(str) <= 64 {
		if v, err := strconv.ParseFloat(str, 64); err == nil {
			if math.IsNaN(v) || math.IsInf(v, 0) {
				return 0, false, ""
			}
			return v, true, ""
		}
		switch strings.ToLower(str) {
		case "true", "on", "open", "online":
			return 1, true, ""
		case "false", "off", "closed", "offline":
			return 0, true, ""
		}
	}
	if !strings.HasPrefix(str, "{") {
		return 0, false, ""
	}
	var obj map[string]any
	if err := json.Unmarshal([]byte(str), &obj); err != nil {
		return 0, false, ""
	}
	unit, _ := obj["unit"].(string)
	if len(unit) > 16 || !utf8.ValidString(unit) {
		unit = ""
	}
	for _, k := range []string{"value", "val", "v"} {
		switch x := obj[k].(type) {
		case float64:
			return x, true, unit
		case bool:
			if x {
				return 1, true, unit
			}
			return 0, true, unit
		}
	}
	return 0, false, unit
}

// ---------------------------------------------------------------- queries

// TopicInfo summarises a stored topic.
type TopicInfo struct {
	Topic       string   `json:"topic"`
	FirstTS     int64    `json:"first_ts"`
	LastTS      int64    `json:"last_ts"`
	Count       int64    `json:"count"`
	LastPayload string   `json:"last_payload"`
	LastValue   *float64 `json:"last_value"`
	Unit        string   `json:"unit,omitempty"`
	LastClient  string   `json:"last_client,omitempty"`
	Retained    bool     `json:"retained"`
	Source      string   `json:"source,omitempty"`
	Field       string   `json:"field,omitempty"`
}

// PayloadString renders a payload for display: UTF-8 text as is, binary as hex.
func PayloadString(p []byte) string {
	if utf8.Valid(p) {
		return string(p)
	}
	const hexd = "0123456789abcdef"
	n := len(p)
	if n > 256 {
		n = 256
	}
	var b strings.Builder
	b.WriteString("0x")
	for _, c := range p[:n] {
		b.WriteByte(hexd[c>>4])
		b.WriteByte(hexd[c&15])
	}
	if n < len(p) {
		b.WriteString("…")
	}
	return b.String()
}

// Topics lists all stored topics ordered by name.
func (s *Store) Topics(ctx context.Context) ([]TopicInfo, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT topic, first_ts, last_ts, count, last_payload, last_value, unit, last_client FROM topics ORDER BY topic`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TopicInfo{}
	for rows.Next() {
		var t TopicInfo
		var payload []byte
		var value sql.NullFloat64
		var unit, client sql.NullString
		if err := rows.Scan(&t.Topic, &t.FirstTS, &t.LastTS, &t.Count, &payload, &value, &unit, &client); err != nil {
			return nil, err
		}
		t.LastPayload = PayloadString(payload)
		if value.Valid {
			v := value.Float64
			t.LastValue = &v
		}
		t.Unit, t.LastClient = unit.String, client.String
		if src, field := ingest.SplitSource(t.Topic); field != "" {
			t.Source, t.Field = src, field
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// Point is one aggregated interval of a numeric series.
type Point struct {
	T     int64   `json:"t"` // bucket start, unix ms
	Avg   float64 `json:"avg"`
	Min   float64 `json:"min"`
	Max   float64 `json:"max"`
	Count int64   `json:"count"`
}

// History aggregates numeric values of a topic in [from, to] into at most
// `points` equal time buckets.
func (s *Store) History(ctx context.Context, topic string, from, to time.Time, points int) ([]Point, int64, error) {
	if points <= 0 || points > 5000 {
		points = 500
	}
	f, t := from.UnixMilli(), to.UnixMilli()
	if t <= f {
		return nil, 0, errors.New("'to' must be after 'from'")
	}
	bucket := (t - f + int64(points) - 1) / int64(points)
	if bucket < 1 {
		bucket = 1
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ((ts - ?) / ?) AS b, avg(value), min(value), max(value), count(*)
		FROM messages WHERE topic = ? AND ts >= ? AND ts <= ? AND value IS NOT NULL
		GROUP BY b ORDER BY b`, f, bucket, topic, f, t)
	if err != nil {
		return nil, 0, err
	}
	defer rows.Close()
	out := []Point{}
	for rows.Next() {
		var b int64
		var p Point
		if err := rows.Scan(&b, &p.Avg, &p.Min, &p.Max, &p.Count); err != nil {
			return nil, 0, err
		}
		p.T = f + b*bucket
		out = append(out, p)
	}
	return out, bucket, rows.Err()
}

// StoredMessage is a raw stored message.
type StoredMessage struct {
	Time     int64    `json:"t"`
	Payload  string   `json:"payload"`
	Value    *float64 `json:"value"`
	QoS      int      `json:"qos"`
	Retain   bool     `json:"retain"`
	ClientID string   `json:"client_id"`
}

// Messages returns the latest messages of a topic, newest first.
func (s *Store) Messages(ctx context.Context, topic string, limit int, before time.Time) ([]StoredMessage, error) {
	if limit <= 0 || limit > 1000 {
		limit = 100
	}
	if before.IsZero() {
		before = time.Now().Add(time.Hour)
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ts, payload, value, qos, retain, COALESCE(client_id,'') FROM messages
		WHERE topic = ? AND ts < ? ORDER BY ts DESC, id DESC LIMIT ?`, topic, before.UnixMilli(), limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []StoredMessage{}
	for rows.Next() {
		var m StoredMessage
		var payload []byte
		var value sql.NullFloat64
		var retain int
		if err := rows.Scan(&m.Time, &payload, &value, &m.QoS, &retain, &m.ClientID); err != nil {
			return nil, err
		}
		m.Payload = PayloadString(payload)
		if value.Valid {
			v := value.Float64
			m.Value = &v
		}
		m.Retain = retain == 1
		out = append(out, m)
	}
	return out, rows.Err()
}

// DeleteTopic removes the history and statistics of a topic.
func (s *Store) DeleteTopic(ctx context.Context, topic string) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	lo, hi := topic+ingest.FieldSep, topic+string(rune(ingest.FieldSep[0]+1))
	for _, q := range []string{`DELETE FROM messages WHERE topic=?`, `DELETE FROM messages WHERE topic>=? AND topic<?`,
		`DELETE FROM topics WHERE topic=?`, `DELETE FROM topics WHERE topic>=? AND topic<?`} {
		args := []any{topic}
		if strings.Contains(q, ">=") {
			args = []any{lo, hi}
		}
		if _, err := tx.Exec(q, args...); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// RetainedRow is a persisted retained message.
type RetainedRow struct {
	Topic   string
	Payload []byte
	QoS     byte
	Time    time.Time
}

// LoadRetained returns all persisted retained messages.
func (s *Store) LoadRetained() ([]RetainedRow, error) {
	rows, err := s.db.Query(`SELECT topic, payload, qos, ts FROM retained`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []RetainedRow
	for rows.Next() {
		var r RetainedRow
		var ts int64
		if err := rows.Scan(&r.Topic, &r.Payload, &r.QoS, &ts); err != nil {
			return nil, err
		}
		r.Time = time.UnixMilli(ts)
		out = append(out, r)
	}
	return out, rows.Err()
}

// Info describes the storage state.
type Info struct {
	Path        string `json:"path"`
	SizeBytes   int64  `json:"size_bytes"`
	Messages    int64  `json:"messages"`
	Written     uint64 `json:"written"`
	Dropped     uint64 `json:"dropped"`
	QueueLen    int    `json:"queue_len"`
	RetentionH  int64  `json:"retention_hours"`
	StoreFilter string `json:"store_filter"`
}

// Info returns storage statistics. The message count is cached for 10 s
// because counting rows of a large table is not free.
func (s *Store) Info(ctx context.Context) Info {
	in := Info{Path: s.opts.Path, Written: s.written.Load(), Dropped: s.dropped.Load(), QueueLen: len(s.ops),
		RetentionH: int64(s.opts.Retention / time.Hour), StoreFilter: strings.Join(s.opts.Filters, ",")}
	for _, suffix := range []string{"", "-wal"} {
		if st, err := os.Stat(s.opts.Path + suffix); err == nil {
			in.SizeBytes += st.Size()
		}
	}
	s.countMu.Lock()
	defer s.countMu.Unlock()
	if time.Since(s.countAt) > 10*time.Second {
		var n int64
		if err := s.db.QueryRowContext(ctx, `SELECT count(*) FROM messages`).Scan(&n); err == nil {
			s.countValue, s.countAt = n, time.Now()
		}
	}
	in.Messages = s.countValue
	return in
}

// ---------------------------------------------------------------- users (auth.Store)

// LoadUsers implements auth.Store.
func (s *Store) LoadUsers() ([]auth.User, error) {
	rows, err := s.db.Query(`SELECT username, password_hash, role, acl, created_at FROM users`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []auth.User
	for rows.Next() {
		var u auth.User
		var acl string
		var created int64
		if err := rows.Scan(&u.Username, &u.PasswordHash, &u.Role, &acl, &created); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(acl), &u.ACL); err != nil {
			return nil, fmt.Errorf("user %s: bad acl: %w", u.Username, err)
		}
		u.CreatedAt = time.UnixMilli(created).UTC()
		out = append(out, u)
	}
	return out, rows.Err()
}

// SaveUser implements auth.Store.
func (s *Store) SaveUser(u auth.User) error {
	acl, err := json.Marshal(u.ACL)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(`INSERT INTO users(username, password_hash, role, acl, created_at) VALUES(?,?,?,?,?)
		ON CONFLICT(username) DO UPDATE SET password_hash=excluded.password_hash, role=excluded.role, acl=excluded.acl`,
		u.Username, u.PasswordHash, string(u.Role), string(acl), u.CreatedAt.UnixMilli())
	return err
}

// DeleteUser implements auth.Store.
func (s *Store) DeleteUser(username string) error {
	_, err := s.db.Exec(`DELETE FROM users WHERE username=?`, username)
	return err
}
