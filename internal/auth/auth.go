// Package auth implements authentication of MQTT clients and panel users,
// role based access, per-topic ACL rules and brute-force protection.
package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/InKLaR1TY/mqttmon/internal/packets"
	"github.com/InKLaR1TY/mqttmon/internal/topics"
)

// Role of a user.
type Role string

const (
	RoleAdmin  Role = "admin"  // panel: full control; MQTT: every topic
	RoleViewer Role = "viewer" // panel: read only; MQTT: ACL rules
	RoleDevice Role = "device" // MQTT only, ACL rules
)

// Access levels of an ACL rule.
const (
	AccessRead      = "read"
	AccessWrite     = "write"
	AccessReadWrite = "readwrite"
)

// Rule grants access to topics matched by Pattern. Pattern is a topic
// filter that may contain %u (username) and %c (client ID) placeholders.
type Rule struct {
	Pattern string `json:"pattern"`
	Access  string `json:"access"`
}

// User is a stored account.
type User struct {
	Username     string    `json:"username"`
	PasswordHash string    `json:"-"`
	Role         Role      `json:"role"`
	ACL          []Rule    `json:"acl"`
	CreatedAt    time.Time `json:"created_at"`
}

// Store persists users.
type Store interface {
	LoadUsers() ([]User, error)
	SaveUser(User) error
	DeleteUser(username string) error
}

// Identity is an authenticated principal attached to a connection or HTTP
// session.
type Identity struct {
	Username  string
	Role      Role
	ACL       []Rule
	ClientID  string
	Anonymous bool
}

// Options configure the authenticator.
type Options struct {
	AllowAnonymous bool
	AnonymousACL   []Rule
	MaxFailures    int           // failed logins per IP before blocking
	FailureWindow  time.Duration // window in which failures are counted
	BlockDuration  time.Duration
	BcryptCost     int
}

var (
	ErrBadCredentials = errors.New("bad username or password")
	ErrNotAuthorized  = errors.New("not authorized")
	ErrBlocked        = errors.New("too many failed attempts, try later")
	ErrValidation     = errors.New("validation error")
)

var usernameRe = regexp.MustCompile(`^[A-Za-z0-9_.@-]{1,64}$`)

// Authenticator is safe for concurrent use.
type Authenticator struct {
	opts  Options
	store Store

	mu    sync.RWMutex
	users map[string]*User

	cacheMu  sync.Mutex
	cacheKey []byte
	cache    map[[32]byte]time.Time // successful (user, password, hash) digests

	ipMu sync.Mutex
	ips  map[string]*ipState // keyed by IP and by IP+username

	anonMu sync.RWMutex
}

type ipState struct {
	failures     int
	windowStart  time.Time
	blockedUntil time.Time
}

// New loads users from the store.
func New(store Store, opts Options) (*Authenticator, error) {
	if opts.MaxFailures <= 0 {
		opts.MaxFailures = 10
	}
	if opts.FailureWindow <= 0 {
		opts.FailureWindow = 5 * time.Minute
	}
	if opts.BlockDuration <= 0 {
		opts.BlockDuration = 5 * time.Minute
	}
	if opts.BcryptCost == 0 {
		opts.BcryptCost = bcrypt.DefaultCost
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	a := &Authenticator{opts: opts, store: store, users: map[string]*User{}, cacheKey: key,
		cache: map[[32]byte]time.Time{}, ips: map[string]*ipState{}}
	users, err := store.LoadUsers()
	if err != nil {
		return nil, err
	}
	for i := range users {
		u := users[i]
		a.users[u.Username] = &u
	}
	return a, nil
}

func (a *Authenticator) Anonymous() (bool, []Rule) {
	a.anonMu.RLock()
	defer a.anonMu.RUnlock()
	return a.opts.AllowAnonymous, append([]Rule(nil), a.opts.AnonymousACL...)
}

func (a *Authenticator) SetAnonymous(allow bool, acl []Rule) error {
	if err := ValidateRules(acl); err != nil {
		return err
	}
	a.anonMu.Lock()
	a.opts.AllowAnonymous = allow
	a.opts.AnonymousACL = append([]Rule(nil), acl...)
	a.anonMu.Unlock()
	return nil
}

// UserCount returns the number of users.
func (a *Authenticator) UserCount() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return len(a.users)
}

// ---------------------------------------------------------------- brute force

// Brute-force protection keeps two counters:
//   - per (IP, username): MaxFailures failures block this pair, so an
//     attacker guessing one account does not lock out other users behind the
//     same NAT;
//   - per IP: 5 x MaxFailures failures over any usernames block the whole IP
//     (password spraying across many accounts).
func pairKey(ip, user string) string { return ip + "|" + user }

// Blocked reports whether logins of user from ip are temporarily refused.
func (a *Authenticator) Blocked(ip, user string) bool {
	a.ipMu.Lock()
	defer a.ipMu.Unlock()
	now := time.Now()
	for _, k := range []string{pairKey(ip, user), ip} {
		if s, ok := a.ips[k]; ok && now.Before(s.blockedUntil) {
			return true
		}
	}
	return false
}

func (a *Authenticator) fail(ip, user string) {
	a.ipMu.Lock()
	defer a.ipMu.Unlock()
	now := time.Now()
	if len(a.ips) > 100000 { // bound memory under a distributed attack
		a.pruneLocked(now)
	}
	a.countLocked(pairKey(ip, user), a.opts.MaxFailures, now)
	a.countLocked(ip, a.opts.MaxFailures*5, now)
}

func (a *Authenticator) countLocked(key string, limit int, now time.Time) {
	s, ok := a.ips[key]
	if !ok {
		s = &ipState{windowStart: now}
		a.ips[key] = s
	}
	if now.Sub(s.windowStart) > a.opts.FailureWindow {
		s.failures, s.windowStart = 0, now
	}
	s.failures++
	if s.failures >= limit {
		s.blockedUntil = now.Add(a.opts.BlockDuration)
		s.failures, s.windowStart = 0, now
	}
}

func (a *Authenticator) success(ip, user string) {
	a.ipMu.Lock()
	defer a.ipMu.Unlock()
	k := pairKey(ip, user)
	if s, ok := a.ips[k]; ok && !time.Now().Before(s.blockedUntil) {
		delete(a.ips, k)
	}
}

func (a *Authenticator) pruneLocked(now time.Time) {
	for ip, s := range a.ips {
		if now.After(s.blockedUntil) && now.Sub(s.windowStart) > a.opts.FailureWindow {
			delete(a.ips, ip)
		}
	}
}

// Prune drops expired brute-force records; call periodically.
func (a *Authenticator) Prune() {
	a.ipMu.Lock()
	a.pruneLocked(time.Now())
	a.ipMu.Unlock()
	a.cacheMu.Lock()
	for k, t := range a.cache {
		if time.Since(t) > time.Hour {
			delete(a.cache, k)
		}
	}
	a.cacheMu.Unlock()
}

// ---------------------------------------------------------------- passwords

// verify checks a password against a bcrypt hash. Successful checks are
// cached for an hour under an HMAC digest (keyed by a random per-process
// key), so reconnect storms of many devices do not cost a bcrypt each; the
// cache never stores the password itself.
func (a *Authenticator) verify(u *User, password []byte) bool {
	mac := hmac.New(sha256.New, a.cacheKey)
	mac.Write([]byte(u.Username))
	mac.Write([]byte{0})
	mac.Write(password)
	mac.Write([]byte{0})
	mac.Write([]byte(u.PasswordHash))
	var k [32]byte
	copy(k[:], mac.Sum(nil))
	a.cacheMu.Lock()
	t, ok := a.cache[k]
	a.cacheMu.Unlock()
	if ok && time.Since(t) < time.Hour {
		return true
	}
	if bcrypt.CompareHashAndPassword([]byte(u.PasswordHash), password) != nil {
		return false
	}
	a.cacheMu.Lock()
	if len(a.cache) > 50000 {
		a.cache = map[[32]byte]time.Time{}
	}
	a.cache[k] = time.Now()
	a.cacheMu.Unlock()
	return true
}

// dummyHash is compared against when the user does not exist, so that
// response time does not reveal which usernames exist.
var dummyHash, _ = bcrypt.GenerateFromPassword([]byte("dummy-password-for-timing"), bcrypt.DefaultCost)

func (a *Authenticator) lookup(username string) *User {
	a.mu.RLock()
	defer a.mu.RUnlock()
	u := a.users[username]
	if u == nil {
		return nil
	}
	cp := *u
	cp.ACL = append([]Rule(nil), u.ACL...)
	return &cp
}

// AuthenticateMQTT checks CONNECT credentials and returns the identity or the
// CONNACK return code to refuse with.
func (a *Authenticator) AuthenticateMQTT(c *packets.Connect, ip string) (*Identity, byte) {
	if a.Blocked(ip, c.Username) {
		return nil, packets.ConnRefusedNotAuthorized
	}
	if !c.UsernameFlag {
		if allow, acl := a.Anonymous(); allow {
			return &Identity{Anonymous: true, ClientID: c.ClientID, ACL: acl}, packets.ConnAccepted
		}
		return nil, packets.ConnRefusedNotAuthorized
	}
	u := a.lookup(c.Username)
	if u == nil {
		_ = bcrypt.CompareHashAndPassword(dummyHash, c.Password)
		a.fail(ip, c.Username)
		return nil, packets.ConnRefusedBadCredentials
	}
	if !a.verify(u, c.Password) {
		a.fail(ip, c.Username)
		return nil, packets.ConnRefusedBadCredentials
	}
	a.success(ip, c.Username)
	return &Identity{Username: u.Username, Role: u.Role, ACL: u.ACL, ClientID: c.ClientID}, packets.ConnAccepted
}

// Login authenticates a panel user (admin or viewer).
func (a *Authenticator) Login(username, password, ip string) (*Identity, error) {
	if a.Blocked(ip, username) {
		return nil, ErrBlocked
	}
	u := a.lookup(username)
	if u == nil {
		_ = bcrypt.CompareHashAndPassword(dummyHash, []byte(password))
		a.fail(ip, username)
		return nil, ErrBadCredentials
	}
	if !a.verify(u, []byte(password)) {
		a.fail(ip, username)
		return nil, ErrBadCredentials
	}
	if u.Role != RoleAdmin && u.Role != RoleViewer {
		a.fail(ip, username)
		return nil, ErrNotAuthorized
	}
	a.success(ip, username)
	return &Identity{Username: u.Username, Role: u.Role, ACL: u.ACL}, nil
}

// Current returns the up-to-date identity of a panel user, or nil if the
// user was deleted or lost panel access.
func (a *Authenticator) Current(username string) *Identity {
	u := a.lookup(username)
	if u == nil || (u.Role != RoleAdmin && u.Role != RoleViewer) {
		return nil
	}
	return &Identity{Username: u.Username, Role: u.Role, ACL: u.ACL}
}

// ---------------------------------------------------------------- ACL

func expand(pattern string, id *Identity) (string, bool) {
	if !strings.Contains(pattern, "%") {
		return pattern, true
	}
	// A username or client ID containing wildcards or separators must not be
	// able to widen a placeholder rule.
	if strings.Contains(pattern, "%u") {
		if id.Username == "" || strings.ContainsAny(id.Username, "+#/") {
			return "", false
		}
		pattern = strings.ReplaceAll(pattern, "%u", id.Username)
	}
	if strings.Contains(pattern, "%c") {
		if id.ClientID == "" || strings.ContainsAny(id.ClientID, "+#/") {
			return "", false
		}
		pattern = strings.ReplaceAll(pattern, "%c", id.ClientID)
	}
	return pattern, true
}

func allows(access, want string) bool {
	return access == AccessReadWrite || access == want
}

// CanPublish reports whether id may publish to topic. Topics starting with
// '$' are reserved for the broker and never writable by clients.
func (a *Authenticator) CanPublish(id *Identity, topic string) bool {
	if strings.HasPrefix(topic, "$") {
		return false
	}
	if id.Role == RoleAdmin {
		return true
	}
	for _, r := range id.ACL {
		if !allows(r.Access, AccessWrite) {
			continue
		}
		if p, ok := expand(r.Pattern, id); ok && topics.Match(p, topic) {
			return true
		}
	}
	return false
}

// CanSubscribe reports whether id may subscribe to filter: some read rule
// must cover every topic the filter can match.
func (a *Authenticator) CanSubscribe(id *Identity, filter string) bool {
	if id.Role == RoleAdmin {
		return true
	}
	for _, r := range id.ACL {
		if !allows(r.Access, AccessRead) {
			continue
		}
		if p, ok := expand(r.Pattern, id); ok && topics.Covers(p, filter) {
			return true
		}
	}
	return false
}

// ---------------------------------------------------------------- management

// ValidateRules checks ACL rules.
func ValidateRules(rules []Rule) error {
	for _, r := range rules {
		switch r.Access {
		case AccessRead, AccessWrite, AccessReadWrite:
		default:
			return fmt.Errorf("%w: access must be read, write or readwrite", ErrValidation)
		}
		probe := strings.NewReplacer("%u", "u", "%c", "c").Replace(r.Pattern)
		if !topics.ValidFilter(probe) {
			return fmt.Errorf("%w: invalid ACL pattern %q", ErrValidation, r.Pattern)
		}
	}
	return nil
}

// ValidatePassword enforces a minimal password policy.
func ValidatePassword(p string) error {
	if len(p) < 8 {
		return fmt.Errorf("%w: password must be at least 8 characters", ErrValidation)
	}
	if len(p) > 72 { // bcrypt limit
		return fmt.Errorf("%w: password must be at most 72 bytes", ErrValidation)
	}
	return nil
}

// Users returns all users sorted by name (without password hashes).
func (a *Authenticator) Users() []User {
	a.mu.RLock()
	defer a.mu.RUnlock()
	out := make([]User, 0, len(a.users))
	for _, u := range a.users {
		cp := *u
		cp.PasswordHash = ""
		if cp.ACL == nil {
			cp.ACL = []Rule{}
		}
		out = append(out, cp)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Username < out[j].Username })
	return out
}

// PutUser creates or updates a user. An empty password keeps the existing
// one (and is an error for a new user). passwordHash, if set, is used as is
// (provisioning from a users file).
func (a *Authenticator) PutUser(username, password, passwordHash string, role Role, acl []Rule) error {
	if !usernameRe.MatchString(username) {
		return fmt.Errorf("%w: username must be 1-64 characters [A-Za-z0-9_.@-]", ErrValidation)
	}
	switch role {
	case RoleAdmin, RoleViewer, RoleDevice:
	default:
		return fmt.Errorf("%w: role must be admin, viewer or device", ErrValidation)
	}
	if acl == nil {
		acl = []Rule{}
	}
	if err := ValidateRules(acl); err != nil {
		return err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	old := a.users[username]
	u := User{Username: username, Role: role, ACL: acl, CreatedAt: time.Now().UTC()}
	if old != nil {
		u.CreatedAt = old.CreatedAt
		u.PasswordHash = old.PasswordHash
	}
	switch {
	case passwordHash != "":
		if _, err := bcrypt.Cost([]byte(passwordHash)); err != nil {
			return fmt.Errorf("%w: password_hash is not a bcrypt hash", ErrValidation)
		}
		u.PasswordHash = passwordHash
	case password != "":
		if err := ValidatePassword(password); err != nil {
			return err
		}
		h, err := bcrypt.GenerateFromPassword([]byte(password), a.opts.BcryptCost)
		if err != nil {
			return err
		}
		u.PasswordHash = string(h)
	case old == nil:
		return fmt.Errorf("%w: password is required for a new user", ErrValidation)
	}
	if old != nil && old.Role == RoleAdmin && role != RoleAdmin && a.adminCountLocked() == 1 {
		return fmt.Errorf("%w: cannot demote the last admin", ErrValidation)
	}
	if err := a.store.SaveUser(u); err != nil {
		return err
	}
	a.users[username] = &u
	return nil
}

func (a *Authenticator) adminCountLocked() int {
	n := 0
	for _, u := range a.users {
		if u.Role == RoleAdmin {
			n++
		}
	}
	return n
}

// DeleteUser removes a user; the last admin cannot be removed.
func (a *Authenticator) DeleteUser(username string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	u, ok := a.users[username]
	if !ok {
		return fmt.Errorf("%w: no such user", ErrValidation)
	}
	if u.Role == RoleAdmin && a.adminCountLocked() == 1 {
		return fmt.Errorf("%w: cannot delete the last admin", ErrValidation)
	}
	if err := a.store.DeleteUser(username); err != nil {
		return err
	}
	delete(a.users, username)
	return nil
}

// RandomPassword returns a random password of n characters.
func RandomPassword(n int) string {
	const alphabet = "abcdefghijkmnpqrstuvwxyzABCDEFGHJKLMNPQRSTUVWXYZ23456789"
	// Rejection sampling avoids modulo bias.
	limit := 256 - 256%len(alphabet)
	out := make([]byte, 0, n)
	buf := make([]byte, 1)
	for len(out) < n {
		if _, err := rand.Read(buf); err != nil {
			panic(err)
		}
		if int(buf[0]) < limit {
			out = append(out, alphabet[int(buf[0])%len(alphabet)])
		}
	}
	return string(out)
}
