// Package api serves the REST and WebSocket API and the embedded web panel.
package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/ingest"
	"github.com/InKLaR1TY/mqttmon/internal/rules"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
)

const (
	cookieName     = "mqttmon_session"
	sessionTTL     = 12 * time.Hour
	maxBodyBytes   = 1 << 20
	csrfHeader     = "X-Requested-With"
	csrfHeaderWant = "mqttmon"
)

// Options configure the HTTP server.
type Options struct {
	SecureCookie    bool // set the Secure attribute (TLS or TLS-terminating proxy)
	TrustProxy      bool // take the client IP from X-Forwarded-For (only behind a trusted proxy)
	MQTTAddr        string
	MQTTSAddr       string
	PublicHost      string
	AnonymousLocked bool
}

// Server is the HTTP handler.
type Server struct {
	b      *broker.Broker
	store  *storage.Store
	auth   *auth.Authenticator
	hub    *Hub
	log    *slog.Logger
	opts   Options
	static fs.FS

	smu      sync.Mutex
	sessions map[[32]byte]*panelSession

	rules *rules.Engine
}

type panelSession struct {
	username string
	expires  time.Time
}

// New creates the API server. static holds the built web panel.
func New(b *broker.Broker, store *storage.Store, a *auth.Authenticator, hub *Hub, static fs.FS, opts Options, log *slog.Logger) *Server {
	return &Server{b: b, store: store, auth: a, hub: hub, static: static, opts: opts, log: log,
		sessions: map[[32]byte]*panelSession{}}
}

// Handler returns the root HTTP handler.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
	})
	mux.HandleFunc("POST /api/auth/login", s.login)
	mux.HandleFunc("POST /api/auth/logout", s.logout)
	mux.HandleFunc("GET /api/auth/me", s.authed(false, s.me))

	mux.HandleFunc("GET /api/stats", s.authed(false, s.stats))
	mux.HandleFunc("GET /api/clients", s.authed(false, s.clients))
	mux.HandleFunc("DELETE /api/clients/{id}", s.authed(true, s.kickClient))
	mux.HandleFunc("DELETE /api/sessions/{id}", s.authed(true, s.deleteSession))
	mux.HandleFunc("GET /api/topics", s.authed(false, s.topics))
	mux.HandleFunc("GET /api/history", s.authed(false, s.history))
	mux.HandleFunc("GET /api/messages", s.authed(false, s.messages))
	mux.HandleFunc("DELETE /api/topics", s.authed(true, s.deleteTopic))
	mux.HandleFunc("DELETE /api/retained", s.authed(true, s.clearRetained))
	mux.HandleFunc("POST /api/publish", s.authed(true, s.publish))
	mux.HandleFunc("GET /api/users", s.authed(true, s.listUsers))
	mux.HandleFunc("PUT /api/users/{name}", s.authed(true, s.putUser))
	mux.HandleFunc("DELETE /api/users/{name}", s.authed(true, s.deleteUser))
	mux.HandleFunc("GET /api/ws", s.authed(false, s.ws))
	s.routesExtra(mux)
	mux.HandleFunc("/api/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, http.StatusNotFound, "not found")
	})
	mux.Handle("/", s.spa())
	return s.middleware(mux)
}

// ---------------------------------------------------------------- middleware

func (s *Server) middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("X-Frame-Options", "DENY")
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")
		h.Set("Cross-Origin-Opener-Policy", "same-origin")
		h.Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; "+
			"img-src 'self' data:; connect-src 'self'; font-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
		if r.TLS != nil {
			h.Set("Strict-Transport-Security", "max-age=31536000")
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			h.Set("Cache-Control", "no-store")
		}
		defer func() {
			if v := recover(); v != nil {
				s.log.Error("http handler panic", "path", r.URL.Path, "panic", v)
				writeError(w, http.StatusInternalServerError, "internal error")
			}
		}()
		// CSRF protection for state-changing requests: browsers cannot send a
		// custom header cross-origin without a CORS preflight (which this
		// server never approves), and the session cookie is SameSite=Strict.
		if r.Method != http.MethodGet && r.Method != http.MethodHead && r.Method != http.MethodOptions {
			if r.Header.Get(csrfHeader) != csrfHeaderWant || !sameOrigin(r) {
				writeError(w, http.StatusForbidden, "cross-site request rejected")
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBodyBytes)
		}
		next.ServeHTTP(w, r)
	})
}

func sameOrigin(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true // non-browser client (curl, scripts)
	}
	u, err := url.Parse(origin)
	return err == nil && strings.EqualFold(u.Host, r.Host)
}

func (s *Server) clientIP(r *http.Request) string {
	if s.opts.TrustProxy {
		// The right-most entry is the one added by our trusted proxy; entries
		// to its left come from the client and can be forged.
		if xff := r.Header.Get("X-Forwarded-For"); xff != "" {
			parts := strings.Split(xff, ",")
			if ip := strings.TrimSpace(parts[len(parts)-1]); ip != "" {
				return ip
			}
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

type ctxKey struct{}

func identityFrom(r *http.Request) *auth.Identity {
	id, _ := r.Context().Value(ctxKey{}).(*auth.Identity)
	return id
}

// authed wraps a handler with session authentication; admin restricts it to
// the admin role. Roles are re-read on every request, so demoting or
// deleting a user takes effect immediately.
func (s *Server) authed(admin bool, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		username, ok := s.sessionUser(r)
		if !ok {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		id := s.auth.Current(username)
		if id == nil {
			writeError(w, http.StatusUnauthorized, "authentication required")
			return
		}
		if admin && id.Role != auth.RoleAdmin {
			writeError(w, http.StatusForbidden, "administrator role required")
			return
		}
		h(w, r.WithContext(context.WithValue(r.Context(), ctxKey{}, id)))
	}
}

// ---------------------------------------------------------------- sessions

func tokenKey(token string) [32]byte { return sha256.Sum256([]byte(token)) }

func (s *Server) sessionUser(r *http.Request) (string, bool) {
	c, err := r.Cookie(cookieName)
	if err != nil || len(c.Value) < 32 {
		return "", false
	}
	k := tokenKey(c.Value)
	s.smu.Lock()
	defer s.smu.Unlock()
	ps, ok := s.sessions[k]
	if !ok {
		return "", false
	}
	if time.Now().After(ps.expires) {
		delete(s.sessions, k)
		return "", false
	}
	return ps.username, true
}

func (s *Server) sessionAlive(token string) func() bool {
	k := tokenKey(token)
	return func() bool {
		s.smu.Lock()
		ps, ok := s.sessions[k]
		s.smu.Unlock()
		return ok && time.Now().Before(ps.expires) && s.auth.Current(ps.username) != nil
	}
}

// PruneSessions removes expired panel sessions; call periodically.
func (s *Server) PruneSessions() {
	s.smu.Lock()
	defer s.smu.Unlock()
	now := time.Now()
	for k, ps := range s.sessions {
		if now.After(ps.expires) {
			delete(s.sessions, k)
		}
	}
}

func (s *Server) dropUserSessions(username string) {
	s.smu.Lock()
	defer s.smu.Unlock()
	for k, ps := range s.sessions {
		if ps.username == username {
			delete(s.sessions, k)
		}
	}
}

func (s *Server) setCookie(w http.ResponseWriter, r *http.Request, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{Name: cookieName, Value: value, Path: "/", MaxAge: maxAge, HttpOnly: true,
		SameSite: http.SameSiteStrictMode, Secure: s.opts.SecureCookie || r.TLS != nil})
}

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	ip := s.clientIP(r)
	id, err := s.auth.Login(req.Username, req.Password, ip)
	if err != nil {
		status := http.StatusUnauthorized
		msg := "invalid username or password"
		switch {
		case errors.Is(err, auth.ErrBlocked):
			status, msg = http.StatusTooManyRequests, err.Error()
		case errors.Is(err, auth.ErrNotAuthorized):
			status, msg = http.StatusForbidden, "this account has no access to the panel"
		}
		s.log.Warn("panel login failed", "user", req.Username, "ip", ip, "err", err)
		s.event("login_failed", rules.LevelWarn, req.Username, "Неудачный вход в панель: "+truncStr(req.Username, 64)+" с адреса "+ip, nil)
		writeError(w, status, msg)
		return
	}
	buf := make([]byte, 32)
	if _, err := rand.Read(buf); err != nil {
		writeError(w, http.StatusInternalServerError, "internal error")
		return
	}
	token := base64.RawURLEncoding.EncodeToString(buf)
	s.smu.Lock()
	s.sessions[tokenKey(token)] = &panelSession{username: id.Username, expires: time.Now().Add(sessionTTL)}
	s.smu.Unlock()
	s.setCookie(w, r, token, int(sessionTTL/time.Second))
	s.log.Info("panel login", "user", id.Username, "ip", ip)
	s.event("login", rules.LevelInfo, id.Username, "Вход в панель: "+id.Username+" с адреса "+ip, nil)
	writeJSON(w, http.StatusOK, map[string]any{"username": id.Username, "role": id.Role})
}

func (s *Server) logout(w http.ResponseWriter, r *http.Request) {
	if c, err := r.Cookie(cookieName); err == nil {
		s.smu.Lock()
		delete(s.sessions, tokenKey(c.Value))
		s.smu.Unlock()
	}
	s.setCookie(w, r, "", -1)
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) me(w http.ResponseWriter, r *http.Request) {
	id := identityFrom(r)
	writeJSON(w, http.StatusOK, map[string]any{"username": id.Username, "role": id.Role, "version": broker.Version})
}

// ---------------------------------------------------------------- data

// topicFilter returns nil for administrators (everything visible) and, for
// viewers, a predicate that allows only topics their ACL lets them read —
// the panel shows a viewer exactly what it could subscribe to over MQTT.
func (s *Server) topicFilter(id *auth.Identity) func(string) bool {
	if id.Role == auth.RoleAdmin {
		return nil
	}
	name := id.Username
	return func(topic string) bool {
		base, _ := ingest.SplitSource(topic)
		cur := s.auth.Current(name) // current ACL: changes apply to open WebSockets too
		return cur != nil && s.auth.CanSubscribe(cur, base)
	}
}

func (s *Server) canSee(r *http.Request, topic string) bool {
	f := s.topicFilter(identityFrom(r))
	return f == nil || f(topic)
}

// StatsPayload combines broker and storage statistics.
func (s *Server) StatsPayload(ctx context.Context) any {
	return map[string]any{"broker": s.b.Stats(), "storage": s.store.Info(ctx)}
}

func (s *Server) stats(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.StatsPayload(r.Context()))
}

func (s *Server) clients(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.b.Clients())
}

func (s *Server) kickClient(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !s.b.Disconnect(id) {
		writeError(w, http.StatusNotFound, "client is not connected")
		return
	}
	s.log.Info("client disconnected by admin", "client_id", id, "admin", identityFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]string{"status": "disconnected"})
}

func (s *Server) deleteSession(w http.ResponseWriter, r *http.Request) {
	if !s.b.DeleteSession(r.PathValue("id")) {
		writeError(w, http.StatusConflict, "session not found or client is connected")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) topics(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.Topics(r.Context())
	if err != nil {
		s.internal(w, err)
		return
	}
	retained := s.b.RetainedTopics()
	visible := list[:0]
	for _, t := range list {
		if s.canSee(r, t.Topic) {
			t.Retained = retained[t.Topic]
			visible = append(visible, t)
		}
	}
	writeJSON(w, http.StatusOK, visible)
}

func parseTime(v string, def time.Time) (time.Time, error) {
	if v == "" {
		return def, nil
	}
	if ms, err := strconv.ParseInt(v, 10, 64); err == nil {
		return time.UnixMilli(ms), nil
	}
	return time.Parse(time.RFC3339, v)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	topic := q.Get("topic")
	if topic == "" {
		writeError(w, http.StatusBadRequest, "topic is required")
		return
	}
	if !s.canSee(r, topic) {
		writeError(w, http.StatusForbidden, "no read access to this topic")
		return
	}
	now := time.Now()
	to, err1 := parseTime(q.Get("to"), now)
	from, err2 := parseTime(q.Get("from"), to.Add(-time.Hour))
	if err1 != nil || err2 != nil {
		writeError(w, http.StatusBadRequest, "from/to must be unix milliseconds or RFC 3339")
		return
	}
	points, _ := strconv.Atoi(q.Get("points"))
	data, bucket, err := s.store.History(r.Context(), topic, from, to, points)
	if err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"topic": topic, "from": from.UnixMilli(), "to": to.UnixMilli(),
		"bucket_ms": bucket, "points": data})
}

func (s *Server) messages(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	topic := q.Get("topic")
	if topic == "" {
		writeError(w, http.StatusBadRequest, "topic is required")
		return
	}
	if !s.canSee(r, topic) {
		writeError(w, http.StatusForbidden, "no read access to this topic")
		return
	}
	limit, _ := strconv.Atoi(q.Get("limit"))
	before, err := parseTime(q.Get("before"), time.Time{})
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad 'before'")
		return
	}
	list, err := s.store.Messages(r.Context(), topic, limit, before)
	if err != nil {
		s.internal(w, err)
		return
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) deleteTopic(w http.ResponseWriter, r *http.Request) {
	topic := r.URL.Query().Get("topic")
	if topic == "" {
		writeError(w, http.StatusBadRequest, "topic is required")
		return
	}
	if err := s.store.DeleteTopic(r.Context(), topic); err != nil {
		s.internal(w, err)
		return
	}
	s.log.Info("topic history deleted", "topic", topic, "admin", identityFrom(r).Username)
	writeJSON(w, http.StatusOK, map[string]string{"status": "deleted"})
}

func (s *Server) clearRetained(w http.ResponseWriter, r *http.Request) {
	topic := r.URL.Query().Get("topic")
	if !s.b.ClearRetained(topic) {
		writeError(w, http.StatusNotFound, "no retained message on this topic")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "cleared"})
}

func (s *Server) publish(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Topic   string `json:"topic"`
		Payload string `json:"payload"`
		QoS     byte   `json:"qos"`
		Retain  bool   `json:"retain"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if len(req.Payload) > s.b.Config().MaxPacketSize {
		writeError(w, http.StatusBadRequest, "payload too large")
		return
	}
	if err := s.b.Publish(req.Topic, []byte(req.Payload), req.QoS, req.Retain, identityFrom(r).Username); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"status": "published"})
}

// ---------------------------------------------------------------- users

func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.auth.Users())
}

func (s *Server) putUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req struct {
		Password string      `json:"password"`
		Role     auth.Role   `json:"role"`
		ACL      []auth.Rule `json:"acl"`
	}
	if !readJSON(w, r, &req) {
		return
	}
	if err := s.auth.PutUser(name, req.Password, "", req.Role, req.ACL); err != nil {
		if errors.Is(err, auth.ErrValidation) {
			writeError(w, http.StatusBadRequest, err.Error())
		} else {
			s.internal(w, err)
		}
		return
	}
	// Credentials or rights changed: existing MQTT connections of this user
	// must re-authenticate with the new settings.
	n := s.b.DisconnectUser(name)
	if req.Password != "" && name != identityFrom(r).Username {
		s.dropUserSessions(name)
	}
	s.log.Info("user saved", "user", name, "role", req.Role, "admin", identityFrom(r).Username, "mqtt_disconnected", n)
	writeJSON(w, http.StatusOK, map[string]any{"status": "saved", "disconnected": n})
}

func (s *Server) deleteUser(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if err := s.auth.DeleteUser(name); err != nil {
		if errors.Is(err, auth.ErrValidation) {
			writeError(w, http.StatusBadRequest, err.Error())
		} else {
			s.internal(w, err)
		}
		return
	}
	n := s.b.DisconnectUser(name)
	s.dropUserSessions(name)
	s.log.Info("user deleted", "user", name, "admin", identityFrom(r).Username, "mqtt_disconnected", n)
	writeJSON(w, http.StatusOK, map[string]any{"status": "deleted", "disconnected": n})
}

// ---------------------------------------------------------------- websocket

func (s *Server) ws(w http.ResponseWriter, r *http.Request) {
	// Accept verifies that the Origin header matches the Host (no
	// cross-site WebSocket hijacking).
	if f := r.URL.Query().Get("stream"); f != "" && !validFilter(f) {
		writeError(w, http.StatusBadRequest, "invalid topic filter")
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	c, _ := r.Cookie(cookieName)
	if r.URL.Query().Has("stream") {
		filter := r.URL.Query().Get("stream")
		if filter == "" {
			filter = "#"
		}
		s.hub.serveStream(r.Context(), conn, s.sessionAlive(c.Value), s.topicFilter(identityFrom(r)), filter)
		return
	}
	hello, _ := json.Marshal(map[string]any{"type": "stats", "data": s.StatsPayload(r.Context())})
	s.hub.serve(r.Context(), conn, s.sessionAlive(c.Value), s.topicFilter(identityFrom(r)), hello)
}

// ---------------------------------------------------------------- static

func (s *Server) spa() http.Handler {
	files := http.FileServer(http.FS(s.static))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method not allowed")
			return
		}
		p := strings.TrimPrefix(r.URL.Path, "/")
		if p != "" {
			if st, err := fs.Stat(s.static, p); err == nil && !st.IsDir() {
				if strings.HasPrefix(p, "assets/") {
					w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
				}
				files.ServeHTTP(w, r)
				return
			}
		}
		// SPA fallback: unknown paths get index.html.
		f, err := s.static.Open("index.html")
		if err != nil {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusOK)
			io.WriteString(w, "mqttmon: web panel is not built into this binary; the API is available under /api/\n")
			return
		}
		defer f.Close()
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.Header().Set("Cache-Control", "no-cache")
		io.Copy(w, f)
	})
}

// ---------------------------------------------------------------- helpers

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func (s *Server) internal(w http.ResponseWriter, err error) {
	s.log.Error("api error", "err", err)
	writeError(w, http.StatusInternalServerError, "internal error")
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		writeError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return false
	}
	return true
}
