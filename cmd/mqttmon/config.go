package main

import (
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
)

// Config is the full runtime configuration. Every field can be set with a
// command line flag or an MQTTMON_* environment variable (flags win).
type Config struct {
	MQTTAddr        string
	MQTTSAddr       string
	HTTPAddr        string
	TLSCert         string
	TLSKey          string
	HTTPTLS         bool
	DataDir         string
	LogLevel        string
	LogFormat       string
	AllowAnonymous  bool
	AnonymousACL    string
	AdminUser       string
	AdminPassword   string
	UsersFile       string
	MaxConnections  int
	MaxPacketSize   int
	MaxInflight     int
	MaxQueued       int
	ConnectTimeout  time.Duration
	SessionExpiry   time.Duration
	RateLimit       float64
	SysInterval     time.Duration
	RetentionDays   int
	StoreTopics     string
	StoreMaxPayld   int
	AuthMaxFails    int
	AuthBlock       time.Duration
	SecureCookie    bool
	TrustProxy      bool
	PublicHost      string
	AnonymousLocked bool
}

func env(name, def string) string {
	if v, ok := os.LookupEnv("MQTTMON_" + name); ok {
		return v
	}
	return def
}

func envInt(name string, def int) int {
	if v, err := strconv.Atoi(env(name, "")); err == nil {
		return v
	}
	return def
}

func envBool(name string, def bool) bool {
	if v, err := strconv.ParseBool(env(name, "")); err == nil {
		return v
	}
	return def
}

func envDur(name string, def time.Duration) time.Duration {
	if v, err := time.ParseDuration(env(name, "")); err == nil {
		return v
	}
	return def
}

func envFloat(name string, def float64) float64 {
	if v, err := strconv.ParseFloat(env(name, ""), 64); err == nil {
		return v
	}
	return def
}

func parseConfig(args []string) (*Config, error) {
	c := &Config{}
	fs := flag.NewFlagSet("mqttmon", flag.ContinueOnError)
	fs.StringVar(&c.MQTTAddr, "mqtt-addr", env("MQTT_ADDR", ":1883"), "MQTT TCP listen address (empty disables) [MQTTMON_MQTT_ADDR]")
	fs.StringVar(&c.MQTTSAddr, "mqtts-addr", env("MQTTS_ADDR", ""), "MQTT over TLS listen address, e.g. :8883 [MQTTMON_MQTTS_ADDR]")
	fs.StringVar(&c.HTTPAddr, "http-addr", env("HTTP_ADDR", ":8080"), "web panel / API listen address [MQTTMON_HTTP_ADDR]")
	fs.StringVar(&c.TLSCert, "tls-cert", env("TLS_CERT", ""), "TLS certificate (PEM) [MQTTMON_TLS_CERT]")
	fs.StringVar(&c.TLSKey, "tls-key", env("TLS_KEY", ""), "TLS private key (PEM) [MQTTMON_TLS_KEY]")
	fs.BoolVar(&c.HTTPTLS, "http-tls", envBool("HTTP_TLS", false), "serve the panel over HTTPS using the TLS certificate [MQTTMON_HTTP_TLS]")
	fs.StringVar(&c.DataDir, "data-dir", env("DATA_DIR", "./data"), "directory for the SQLite database [MQTTMON_DATA_DIR]")
	fs.StringVar(&c.LogLevel, "log-level", env("LOG_LEVEL", "info"), "debug, info, warn or error [MQTTMON_LOG_LEVEL]")
	fs.StringVar(&c.LogFormat, "log-format", env("LOG_FORMAT", "text"), "text or json [MQTTMON_LOG_FORMAT]")
	fs.BoolVar(&c.AllowAnonymous, "allow-anonymous", envBool("ALLOW_ANONYMOUS", false), "accept MQTT clients without username [MQTTMON_ALLOW_ANONYMOUS]")
	fs.StringVar(&c.AnonymousACL, "anonymous-acl", env("ANONYMOUS_ACL", "readwrite:#"), "ACL of anonymous clients: access:pattern[,access:pattern] [MQTTMON_ANONYMOUS_ACL]")
	fs.StringVar(&c.AdminUser, "admin-user", env("ADMIN_USER", "admin"), "initial administrator name [MQTTMON_ADMIN_USER]")
	fs.StringVar(&c.AdminPassword, "admin-password", env("ADMIN_PASSWORD", ""), "initial administrator password; random if empty [MQTTMON_ADMIN_PASSWORD]")
	fs.StringVar(&c.UsersFile, "users-file", env("USERS_FILE", ""), "JSON file with users to provision at start-up [MQTTMON_USERS_FILE]")
	fs.IntVar(&c.MaxConnections, "max-connections", envInt("MAX_CONNECTIONS", 10000), "maximum concurrent MQTT connections [MQTTMON_MAX_CONNECTIONS]")
	fs.IntVar(&c.MaxPacketSize, "max-packet-size", envInt("MAX_PACKET_SIZE", 256*1024), "maximum MQTT packet size, bytes [MQTTMON_MAX_PACKET_SIZE]")
	fs.IntVar(&c.MaxInflight, "max-inflight", envInt("MAX_INFLIGHT", 32), "unacknowledged QoS 1 messages per client [MQTTMON_MAX_INFLIGHT]")
	fs.IntVar(&c.MaxQueued, "max-queued", envInt("MAX_QUEUED", 1000), "queued QoS 1 messages per session [MQTTMON_MAX_QUEUED]")
	fs.DurationVar(&c.ConnectTimeout, "connect-timeout", envDur("CONNECT_TIMEOUT", 10*time.Second), "time allowed to send CONNECT [MQTTMON_CONNECT_TIMEOUT]")
	fs.DurationVar(&c.SessionExpiry, "session-expiry", envDur("SESSION_EXPIRY", 7*24*time.Hour), "remove offline persistent sessions after this, 0 = never [MQTTMON_SESSION_EXPIRY]")
	fs.Float64Var(&c.RateLimit, "rate-limit", envFloat("RATE_LIMIT", 0), "PUBLISH packets per second per client, 0 = unlimited [MQTTMON_RATE_LIMIT]")
	fs.DurationVar(&c.SysInterval, "sys-interval", envDur("SYS_INTERVAL", 10*time.Second), "$SYS topics update period, 0 disables [MQTTMON_SYS_INTERVAL]")
	fs.IntVar(&c.RetentionDays, "retention-days", envInt("RETENTION_DAYS", 30), "telemetry history retention in days, 0 = forever [MQTTMON_RETENTION_DAYS]")
	fs.StringVar(&c.StoreTopics, "store-topics", env("STORE_TOPICS", "#"), "comma separated topic filters to store in history, empty = none [MQTTMON_STORE_TOPICS]")
	fs.IntVar(&c.StoreMaxPayld, "store-max-payload", envInt("STORE_MAX_PAYLOAD", 4096), "payload bytes kept per stored message [MQTTMON_STORE_MAX_PAYLOAD]")
	fs.IntVar(&c.AuthMaxFails, "auth-max-failures", envInt("AUTH_MAX_FAILURES", 10), "failed logins per IP before it is blocked [MQTTMON_AUTH_MAX_FAILURES]")
	fs.DurationVar(&c.AuthBlock, "auth-block", envDur("AUTH_BLOCK", 5*time.Minute), "how long an IP stays blocked [MQTTMON_AUTH_BLOCK]")
	fs.BoolVar(&c.SecureCookie, "secure-cookie", envBool("SECURE_COOKIE", false), "mark the session cookie Secure (behind an HTTPS proxy) [MQTTMON_SECURE_COOKIE]")
	fs.BoolVar(&c.TrustProxy, "trust-proxy", envBool("TRUST_PROXY", false), "take client IP from X-Forwarded-For [MQTTMON_TRUST_PROXY]")
	fs.StringVar(&c.PublicHost, "public-host", env("PUBLIC_HOST", ""), "broker address shown to devices in the panel, e.g. 192.168.1.10 [MQTTMON_PUBLIC_HOST]")
	if err := fs.Parse(args); err != nil {
		return nil, err
	}
	c.AnonymousLocked = envBool("ALLOW_ANONYMOUS", false)
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "allow-anonymous" {
			c.AnonymousLocked = true
		}
	})
	if (c.MQTTSAddr != "" || c.HTTPTLS) && (c.TLSCert == "" || c.TLSKey == "") {
		return nil, fmt.Errorf("TLS listeners need both MQTTMON_TLS_CERT and MQTTMON_TLS_KEY")
	}
	if c.MQTTAddr == "" && c.MQTTSAddr == "" {
		return nil, fmt.Errorf("no MQTT listener configured")
	}
	if _, err := parseACL(c.AnonymousACL); err != nil {
		return nil, err
	}
	return c, nil
}

// parseACL parses "access:pattern,access:pattern".
func parseACL(s string) ([]auth.Rule, error) {
	var rules []auth.Rule
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		access, pattern, ok := strings.Cut(part, ":")
		if !ok {
			return nil, fmt.Errorf("ACL entry %q must be access:pattern", part)
		}
		rules = append(rules, auth.Rule{Access: access, Pattern: pattern})
	}
	if err := auth.ValidateRules(rules); err != nil {
		return nil, err
	}
	return rules, nil
}

func splitFilters(s string) []string {
	var out []string
	for _, f := range strings.Split(s, ",") {
		if f = strings.TrimSpace(f); f != "" {
			out = append(out, f)
		}
	}
	return out
}
