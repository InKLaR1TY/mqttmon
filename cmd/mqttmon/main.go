// Command mqttmon is a lightweight MQTT 3.1.1 broker with a built-in
// telemetry store and web monitoring panel.
package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/bcrypt"

	"github.com/InKLaR1TY/mqttmon/internal/api"
	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/rules"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
	"github.com/InKLaR1TY/mqttmon/web"
)

func main() {
	if shouldLaunchConsole(os.Args[1:], isTerminal(os.Stdin), isTerminal(os.Stdout), hasServerEnv()) {
		os.Exit(runLauncher(os.Args[1:]))
	}
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "version":
			fmt.Println("mqttmon", broker.Version)
			return
		case "hash-password":
			os.Exit(hashPassword())
		case "healthcheck":
			os.Exit(healthcheck())
		case "serve":
			os.Args = append(os.Args[:1], os.Args[2:]...)
		}
	}
	serveArgs, closeLog, err := applyLauncherConfig(os.Args[1:])
	if err != nil {
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		os.Exit(2)
	}
	defer closeLog()
	cfg, err := parseConfig(serveArgs)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return
		}
		fmt.Fprintln(os.Stderr, "configuration error:", err)
		os.Exit(2)
	}
	sigCtx, stopSig := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stopSig()
	if err := run(sigCtx, cfg); err != nil {
		slog.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func newLogger(cfg *Config) *slog.Logger {
	var level slog.Level
	_ = level.UnmarshalText([]byte(cfg.LogLevel))
	opts := &slog.HandlerOptions{Level: level}
	if cfg.LogFormat == "json" {
		return slog.New(slog.NewJSONHandler(os.Stdout, opts))
	}
	return slog.New(slog.NewTextHandler(os.Stdout, opts))
}

func run(parent context.Context, cfg *Config) error {
	log := newLogger(cfg)
	slog.SetDefault(log)
	log.Info("starting mqttmon", "version", broker.Version)

	if err := os.MkdirAll(cfg.DataDir, 0o700); err != nil {
		return fmt.Errorf("data dir: %w", err)
	}
	store, err := storage.Open(storage.Options{
		Path:       filepath.Join(cfg.DataDir, "mqttmon.db"),
		Retention:  time.Duration(cfg.RetentionDays) * 24 * time.Hour,
		Filters:    splitFilters(cfg.StoreTopics),
		MaxPayload: cfg.StoreMaxPayld,
	}, log)
	if err != nil {
		return fmt.Errorf("open storage: %w", err)
	}
	defer store.Close()

	anonACL, _ := parseACL(cfg.AnonymousACL)
	authn, err := auth.New(store, auth.Options{
		AllowAnonymous: cfg.AllowAnonymous,
		AnonymousACL:   anonACL,
		MaxFailures:    cfg.AuthMaxFails,
		BlockDuration:  cfg.AuthBlock,
	})
	if err != nil {
		return fmt.Errorf("auth: %w", err)
	}
	if err := provisionUsers(cfg, authn, log); err != nil {
		return err
	}
	if !cfg.AnonymousLocked {
		if on, err := api.ApplySavedAnonymous(context.Background(), store, authn); err != nil {
			log.Warn("saved anonymous access setting ignored", "err", err)
		} else if on {
			log.Warn("anonymous MQTT access is enabled in the panel settings")
		}
	}
	if cfg.AllowAnonymous {
		log.Warn("anonymous MQTT access is enabled", "acl", cfg.AnonymousACL)
	}
	ruleEngine := rules.New(store, log)

	hub := api.NewHub()
	bcfg := broker.DefaultConfig()
	bcfg.MaxConnections = cfg.MaxConnections
	bcfg.MaxPacketSize = cfg.MaxPacketSize
	bcfg.MaxInflight = cfg.MaxInflight
	bcfg.MaxQueued = cfg.MaxQueued
	bcfg.ConnectTimeout = cfg.ConnectTimeout
	bcfg.SessionExpiry = cfg.SessionExpiry
	bcfg.RateLimit = cfg.RateLimit
	bcfg.SysInterval = cfg.SysInterval
	b := broker.New(bcfg, authn, broker.Hooks{
		OnPublish: func(m *broker.Message) {
			store.Add(&storage.Record{Time: m.Time, Topic: m.Topic, Payload: m.Payload, QoS: m.QoS, Retain: m.Retain, ClientID: m.ClientID})
			hub.Publish(m)
			ruleEngine.Observe(m.Topic, m.Payload, m.Time)
		},
		OnRetain: func(topic string, m *broker.Message) {
			if m == nil {
				store.SetRetained(topic, nil, 0, time.Now())
			} else {
				store.SetRetained(topic, m.Payload, m.QoS, m.Time)
			}
		},
		OnClient:      func(string, bool) { hub.ClientsChanged() },
		OnClientEvent: func(ev broker.ClientEvent) { api.LogClientEvent(ruleEngine, ev) },
	}, log)
	defer b.Close()
	rows, err := store.LoadRetained()
	if err != nil {
		return fmt.Errorf("load retained: %w", err)
	}
	msgs := make([]*broker.Message, 0, len(rows))
	for _, r := range rows {
		msgs = append(msgs, &broker.Message{Topic: r.Topic, Payload: r.Payload, QoS: r.QoS, Retain: true, ClientID: "$restored", Time: r.Time})
	}
	b.LoadRetained(msgs)
	log.Info("retained messages restored", "count", len(msgs))

	var tlsCfg *tls.Config
	if cfg.TLSCert != "" && cfg.TLSKey != "" {
		cert, err := tls.LoadX509KeyPair(cfg.TLSCert, cfg.TLSKey)
		if err != nil {
			return fmt.Errorf("load TLS certificate: %w", err)
		}
		tlsCfg = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}

	errc := make(chan error, 4)
	if cfg.MQTTAddr != "" {
		ln, err := net.Listen("tcp", cfg.MQTTAddr)
		if err != nil {
			return fmt.Errorf("mqtt listen: %w", err)
		}
		log.Info("MQTT listener started", "addr", cfg.MQTTAddr)
		go func() { errc <- b.Serve(ln) }()
	}
	if cfg.MQTTSAddr != "" {
		ln, err := tls.Listen("tcp", cfg.MQTTSAddr, tlsCfg)
		if err != nil {
			return fmt.Errorf("mqtts listen: %w", err)
		}
		log.Info("MQTT over TLS listener started", "addr", cfg.MQTTSAddr)
		go func() { errc <- b.Serve(ln) }()
	}

	static, err := fs.Sub(web.Dist, "dist")
	if err != nil {
		return err
	}
	apiSrv := api.New(b, store, authn, hub, static, api.Options{SecureCookie: cfg.SecureCookie || cfg.HTTPTLS, TrustProxy: cfg.TrustProxy,
		MQTTAddr: cfg.MQTTAddr, MQTTSAddr: cfg.MQTTSAddr, PublicHost: cfg.PublicHost, AnonymousLocked: cfg.AnonymousLocked}, log)
	ruleEngine.SetNotifier(hub.Event)
	ruleEngine.SetPublisher(func(topic string, payload []byte) { _ = b.Publish(topic, payload, 1, false, "rules") })
	apiSrv.SetRules(ruleEngine)
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	go hub.Run(ctx, func() any { return apiSrv.StatsPayload(ctx) })
	ruleDone := make(chan struct{})
	go func() {
		ruleEngine.Run(ctx)
		close(ruleDone)
	}()
	defer func() {
		cancel()
		<-ruleDone
	}()
	go func() {
		t := time.NewTicker(time.Minute)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				apiSrv.PruneSessions()
				authn.Prune()
			}
		}
	}()
	httpSrv := &http.Server{
		Addr:              cfg.HTTPAddr,
		Handler:           apiSrv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		IdleTimeout:       120 * time.Second,
		MaxHeaderBytes:    64 << 10,
		TLSConfig:         tlsCfg,
	}
	if cfg.HTTPAddr != "" {
		go func() {
			var err error
			if cfg.HTTPTLS {
				log.Info("web panel started", "url", "https://"+displayAddr(cfg.HTTPAddr))
				err = httpSrv.ListenAndServeTLS("", "")
			} else {
				log.Info("web panel started", "url", "http://"+displayAddr(cfg.HTTPAddr))
				err = httpSrv.ListenAndServe()
			}
			if !errors.Is(err, http.ErrServerClosed) {
				errc <- err
			}
		}()
	}

	select {
	case <-parent.Done():
		log.Info("shutting down")
	case err := <-errc:
		if err != nil {
			log.Error("listener failed", "err", err)
		}
	}
	shCtx, shCancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer shCancel()
	_ = httpSrv.Shutdown(shCtx)
	b.Close()
	cancel()
	log.Info("stopped")
	return nil
}

func displayAddr(a string) string {
	if strings.HasPrefix(a, ":") {
		return "localhost" + a
	}
	return a
}

// usersFile is the JSON format of MQTTMON_USERS_FILE.
type usersFile struct {
	Users []struct {
		Username     string      `json:"username"`
		Password     string      `json:"password"`
		PasswordHash string      `json:"password_hash"`
		Role         auth.Role   `json:"role"`
		ACL          []auth.Rule `json:"acl"`
	} `json:"users"`
}

func provisionUsers(cfg *Config, a *auth.Authenticator, log *slog.Logger) error {
	if cfg.UsersFile != "" {
		data, err := os.ReadFile(cfg.UsersFile)
		if err != nil {
			return fmt.Errorf("users file: %w", err)
		}
		var f usersFile
		dec := json.NewDecoder(strings.NewReader(expandEnv(string(data))))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&f); err != nil {
			return fmt.Errorf("users file %s: %w", cfg.UsersFile, err)
		}
		for _, u := range f.Users {
			if u.Password == "" && u.PasswordHash == "" {
				log.Warn("users file: user has no password, skipped", "user", u.Username)
				continue
			}
			if err := a.PutUser(u.Username, u.Password, u.PasswordHash, u.Role, u.ACL); err != nil {
				return fmt.Errorf("users file, user %q: %w", u.Username, err)
			}
		}
		log.Info("users provisioned from file", "file", cfg.UsersFile, "count", len(f.Users))
	}
	hasAdmin, adminExists := false, false
	for _, u := range a.Users() {
		if u.Username == cfg.AdminUser {
			adminExists = true
		}
		if u.Role == auth.RoleAdmin {
			hasAdmin = true
		}
		if u.Username == cfg.AdminUser && cfg.AdminPassword != "" {
			if err := a.PutUser(u.Username, cfg.AdminPassword, "", auth.RoleAdmin, nil); err != nil {
				return fmt.Errorf("update admin password: %w", err)
			}
			log.Info("administrator password set from MQTTMON_ADMIN_PASSWORD", "user", u.Username)
			hasAdmin = true
		}
	}
	if hasAdmin && (adminExists || cfg.AdminPassword == "") {
		return nil
	}
	pw := cfg.AdminPassword
	generated := pw == ""
	if generated {
		pw = auth.RandomPassword(16)
	}
	if err := a.PutUser(cfg.AdminUser, pw, "", auth.RoleAdmin, nil); err != nil {
		return fmt.Errorf("create admin: %w", err)
	}
	if generated {
		path := filepath.Join(cfg.DataDir, "initial_admin_password")
		// The password is not written to the log (logs are often shipped
		// elsewhere); it is stored in a 0600 file in the data volume.
		if err := os.WriteFile(path, []byte(pw+"\n"), 0o600); err != nil {
			return fmt.Errorf("save generated admin password: %w", err)
		}
		log.Warn("created administrator with a generated password; read it with "+
			"`docker cp <container>:"+path+" ./admin-password.txt` and change it in the panel", "user", cfg.AdminUser, "file", path)
	} else {
		log.Info("created administrator", "user", cfg.AdminUser)
	}
	return nil
}

var envRef = regexp.MustCompile(`\$\{([A-Z_][A-Z0-9_]*)\}`)

// expandEnv replaces ${NAME} references inside JSON strings with
// environment variables (JSON-escaped), so secrets can be kept out of the
// users file. Bare $ signs (bcrypt hashes) are left untouched.
func expandEnv(s string) string {
	return envRef.ReplaceAllStringFunc(s, func(m string) string {
		v, _ := json.Marshal(os.Getenv(envRef.FindStringSubmatch(m)[1]))
		return string(v[1 : len(v)-1])
	})
}

// hashPassword prints a bcrypt hash of a password read from stdin, for
// the password_hash field of a users file.
func hashPassword() int {
	fmt.Fprint(os.Stderr, "password: ")
	line, err := bufio.NewReader(os.Stdin).ReadString('\n')
	if err != nil && line == "" {
		fmt.Fprintln(os.Stderr, "no password given")
		return 1
	}
	pw := strings.TrimRight(line, "\r\n")
	if err := auth.ValidatePassword(pw); err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	h, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Println(string(h))
	return 0
}

// healthcheck is used by the Docker HEALTHCHECK (the image has no curl).
func healthcheck() int {
	addr := env("HTTP_ADDR", ":8080")
	if addr == "" {
		// Panel disabled: check that an MQTT listener accepts connections.
		mqtt := env("MQTT_ADDR", ":1883")
		if mqtt == "" {
			mqtt = env("MQTTS_ADDR", ":8883")
		}
		_, port, err := net.SplitHostPort(mqtt)
		if err != nil {
			return 1
		}
		c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", port), 3*time.Second)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			return 1
		}
		c.Close()
		return 0
	}
	scheme := "http"
	client := &http.Client{Timeout: 3 * time.Second}
	if envBool("HTTP_TLS", false) {
		scheme = "https"
		client.Transport = &http.Transport{TLSClientConfig: &tls.Config{InsecureSkipVerify: true}} // local self-check only
	}
	host, port, err := net.SplitHostPort(addr)
	if err != nil {
		return 1
	}
	if host == "" || host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	resp, err := client.Get(scheme + "://" + net.JoinHostPort(host, port) + "/healthz")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
