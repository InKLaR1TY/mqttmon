package api

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/http/cookiejar"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"

	"golang.org/x/crypto/bcrypt"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/broker"
	"github.com/InKLaR1TY/mqttmon/internal/storage"
)

func setup(t *testing.T) (*httptest.Server, *auth.Authenticator) {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	st, err := storage.Open(storage.Options{Path: filepath.Join(t.TempDir(), "a.db"), Filters: []string{"#"}}, log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	a, err := auth.New(st, auth.Options{BcryptCost: bcrypt.MinCost, MaxFailures: 3})
	if err != nil {
		t.Fatal(err)
	}
	if err := a.PutUser("admin", "admin-password", "", auth.RoleAdmin, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.PutUser("viewer", "viewer-password", "", auth.RoleViewer, nil); err != nil {
		t.Fatal(err)
	}
	if err := a.PutUser("device", "device-password", "", auth.RoleDevice, nil); err != nil {
		t.Fatal(err)
	}
	b := broker.New(broker.DefaultConfig(), a, broker.Hooks{}, log)
	t.Cleanup(b.Close)
	static := fstest.MapFS{"index.html": {Data: []byte("<html>panel</html>")}}
	srv := httptest.NewServer(New(b, st, a, NewHub(), static, Options{}, log).Handler())
	t.Cleanup(srv.Close)
	return srv, a
}

func client(t *testing.T) *http.Client {
	jar, _ := cookiejar.New(nil)
	return &http.Client{Jar: jar}
}

func do(t *testing.T, c *http.Client, method, url, body string, csrf bool) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	if csrf {
		req.Header.Set("X-Requested-With", "mqttmon")
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var out map[string]any
	data, _ := io.ReadAll(resp.Body)
	_ = json.Unmarshal(data, &out)
	return resp.StatusCode, out
}

func TestLoginAndRoles(t *testing.T) {
	srv, _ := setup(t)
	c := client(t)
	if code, _ := do(t, c, "GET", srv.URL+"/api/stats", "", false); code != 401 {
		t.Fatalf("stats without login: %d", code)
	}
	if code, _ := do(t, c, "POST", srv.URL+"/api/auth/login", `{"username":"admin","password":"admin-password"}`, false); code != 403 {
		t.Fatalf("login without CSRF header must be rejected: %d", code)
	}
	if code, _ := do(t, c, "POST", srv.URL+"/api/auth/login", `{"username":"device","password":"device-password"}`, true); code != 403 {
		t.Fatalf("device account must not log into the panel: %d", code)
	}
	if code, _ := do(t, c, "POST", srv.URL+"/api/auth/login", `{"username":"viewer","password":"viewer-password"}`, true); code != 200 {
		t.Fatalf("viewer login: %d", code)
	}
	if code, _ := do(t, c, "GET", srv.URL+"/api/stats", "", false); code != 200 {
		t.Fatalf("viewer stats: %d", code)
	}
	if code, _ := do(t, c, "GET", srv.URL+"/api/users", "", false); code != 403 {
		t.Fatalf("viewer must not list users: %d", code)
	}
	if code, _ := do(t, c, "POST", srv.URL+"/api/publish", `{"topic":"a","payload":"1"}`, true); code != 403 {
		t.Fatalf("viewer must not publish: %d", code)
	}
	if code, _ := do(t, c, "POST", srv.URL+"/api/auth/logout", "", true); code != 200 {
		t.Fatal("logout")
	}
	if code, _ := do(t, c, "GET", srv.URL+"/api/stats", "", false); code != 401 {
		t.Fatalf("after logout: %d", code)
	}

	a := client(t)
	if code, _ := do(t, a, "POST", srv.URL+"/api/auth/login", `{"username":"admin","password":"admin-password"}`, true); code != 200 {
		t.Fatal("admin login")
	}
	if code, body := do(t, a, "PUT", srv.URL+"/api/users/new-dev", `{"password":"short","role":"device","acl":[]}`, true); code != 400 {
		t.Fatalf("weak password must be rejected: %d %v", code, body)
	}
	if code, body := do(t, a, "PUT", srv.URL+"/api/users/new-dev", `{"password":"long-enough-pw","role":"device","acl":[{"pattern":"a/#/b","access":"read"}]}`, true); code != 400 {
		t.Fatalf("bad ACL pattern must be rejected: %d %v", code, body)
	}
	if code, body := do(t, a, "PUT", srv.URL+"/api/users/new-dev", `{"password":"long-enough-pw","role":"device","acl":[{"pattern":"s/%u/#","access":"readwrite"}]}`, true); code != 200 {
		t.Fatalf("create user: %d %v", code, body)
	}
	if code, _ := do(t, a, "DELETE", srv.URL+"/api/users/admin", "", true); code != 400 {
		t.Fatalf("last admin must not be deletable: %d", code)
	}
	if code, _ := do(t, a, "POST", srv.URL+"/api/publish", `{"topic":"$SYS/x","payload":"1"}`, true); code != 400 {
		t.Fatalf("publishing to $SYS must fail: %d", code)
	}
	if code, _ := do(t, a, "POST", srv.URL+"/api/publish", `{"topic":"a/b","payload":"1","qos":1,"retain":true}`, true); code != 200 {
		t.Fatalf("publish: %d", code)
	}
}

func TestLoginBruteForce(t *testing.T) {
	srv, _ := setup(t)
	c := client(t)
	for i := 0; i < 3; i++ {
		do(t, c, "POST", srv.URL+"/api/auth/login", `{"username":"admin","password":"bad"}`, true)
	}
	if code, _ := do(t, c, "POST", srv.URL+"/api/auth/login", `{"username":"admin","password":"admin-password"}`, true); code != 429 {
		t.Fatalf("blocked IP must get 429, got %d", code)
	}
}

func TestSecurityHeadersAndCrossOrigin(t *testing.T) {
	srv, _ := setup(t)
	resp, err := http.Get(srv.URL + "/some/spa/route")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if !strings.Contains(string(body), "panel") {
		t.Fatal("SPA fallback must serve index.html")
	}
	for _, h := range []string{"Content-Security-Policy", "X-Frame-Options", "X-Content-Type-Options", "Referrer-Policy"} {
		if resp.Header.Get(h) == "" {
			t.Errorf("missing header %s", h)
		}
	}
	req, _ := http.NewRequest("POST", srv.URL+"/api/auth/login", strings.NewReader(`{"username":"admin","password":"admin-password"}`))
	req.Header.Set("X-Requested-With", "mqttmon")
	req.Header.Set("Origin", "https://evil.example")
	resp, err = http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != 403 {
		t.Fatalf("cross-origin POST must be rejected, got %d", resp.StatusCode)
	}
	if code, _ := do(t, client(t), "GET", srv.URL+"/api/nope", "", false); code != 404 {
		t.Fatalf("unknown API path: %d", code)
	}
}

func TestSessionCookieAttributes(t *testing.T) {
	srv, _ := setup(t)
	req, _ := http.NewRequest("POST", srv.URL+"/api/auth/login", strings.NewReader(`{"username":"admin","password":"admin-password"}`))
	req.Header.Set("X-Requested-With", "mqttmon")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	sc := resp.Header.Get("Set-Cookie")
	if !strings.Contains(sc, "HttpOnly") || !strings.Contains(sc, "SameSite=Strict") {
		t.Fatalf("cookie attributes: %s", sc)
	}
}

func TestViewerSeesOnlyACLTopics(t *testing.T) {
	srv, a := setup(t)
	if err := a.PutUser("viewer", "", "", auth.RoleViewer, []auth.Rule{{Pattern: "public/#", Access: "read"}}); err != nil {
		t.Fatal(err)
	}
	c := client(t)
	do(t, c, "POST", srv.URL+"/api/auth/login", `{"username":"viewer","password":"viewer-password"}`, true)
	if code, _ := do(t, c, "GET", srv.URL+"/api/history?topic=secret/x", "", false); code != 403 {
		t.Fatalf("viewer history outside ACL: %d", code)
	}
	if code, _ := do(t, c, "GET", srv.URL+"/api/messages?topic=public/x", "", false); code != 200 {
		t.Fatalf("viewer messages inside ACL: %d", code)
	}
}
