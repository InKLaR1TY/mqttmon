package main

import (
	"bufio"
	"bytes"
	"net"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func TestLauncherConfigRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "sub", "launcher.json")
	c, err := loadLauncherConfig(path)
	if err != nil || c.MQTTPort != 1883 || c.HTTPPort != 8080 || c.Configured {
		t.Fatalf("defaults: %+v %v", c, err)
	}
	c.Configured, c.AdminUser, c.MQTTPort, c.PanelFromNetwork = true, "boss", 4000, true
	if err := saveLauncherConfig(path, c); err != nil {
		t.Fatal(err)
	}
	got, err := loadLauncherConfig(path)
	if err != nil || !reflect.DeepEqual(got, c) {
		t.Fatalf("got %+v want %+v (%v)", got, c, err)
	}
	if err := os.WriteFile(path, []byte("{bad"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadLauncherConfig(path); err == nil {
		t.Fatal("expected error for broken json")
	}
}

func TestServerArgs(t *testing.T) {
	c := defaultLauncherConfig()
	a := strings.Join(c.serverArgs("/d", ""), " ")
	if !strings.Contains(a, "--http-addr 127.0.0.1:8080") || strings.Contains(a, "admin-password") {
		t.Fatal(a)
	}
	c.PanelFromNetwork = true
	a = strings.Join(c.serverArgs("/d", "secret123"), " ")
	if !strings.Contains(a, "--http-addr :8080") || !strings.Contains(a, "--admin-password secret123") {
		t.Fatal(a)
	}
	if _, err := parseConfig(c.serverArgs("/d", "secret123")); err != nil {
		t.Fatal(err)
	}
}

func TestFreePorts(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port
	if portFree(busy) {
		t.Fatal("busy port reported free")
	}
	p := nextFreePort(busy, portFree, nil)
	if p == busy || p == 0 || !portFree(p) {
		t.Fatalf("bad next port %d", p)
	}
	if got := nextFreePort(10, func(p int) bool { return p >= 13 }, map[int]bool{13: true}); got != 14 {
		t.Fatalf("got %d", got)
	}
}

func TestFindPython(t *testing.T) {
	cands := [][]string{{"py", "-3"}, {"python"}, {"python3"}}
	got := findPython(cands, func(c []string) bool { return c[0] == "python3" })
	if !reflect.DeepEqual(got, []string{"python3"}) {
		t.Fatal(got)
	}
	if findPython(cands, func([]string) bool { return false }) != nil {
		t.Fatal("expected nil")
	}
}

func TestShouldLaunchConsole(t *testing.T) {
	cases := []struct {
		args          []string
		in, out, envs bool
		want          bool
	}{
		{nil, true, true, false, true},
		{nil, false, true, false, false},
		{nil, true, true, true, false},
		{[]string{"serve"}, true, true, false, false},
		{[]string{"console"}, false, false, true, true},
		{[]string{"--http-addr", ":1"}, true, true, false, false},
	}
	for i, c := range cases {
		if got := shouldLaunchConsole(c.args, c.in, c.out, c.envs); got != c.want {
			t.Errorf("case %d: got %v", i, got)
		}
	}
}

func TestSplitLauncherConfigFlag(t *testing.T) {
	p, rest := splitLauncherConfigFlag([]string{"--launcher-config", "/x/launcher.json", "--log-level", "debug"})
	if p != "/x/launcher.json" || !reflect.DeepEqual(rest, []string{"--log-level", "debug"}) {
		t.Fatal(p, rest)
	}
}

func TestVBSContent(t *testing.T) {
	s := vbsContent(`C:\Users\Иван\mqttmon.exe`, `C:\data\launcher.json`, `C:\Users\Иван`)
	if !strings.Contains(s, `serve --launcher-config`) || !strings.Contains(s, `, 0, False`) {
		t.Fatal(s)
	}
	b := utf16leBOM("аб")
	if !bytes.Equal(b, []byte{0xFF, 0xFE, 0x30, 0x04, 0x31, 0x04}) {
		t.Fatalf("%x", b)
	}
}

func testApp(input string) (*app, *bytes.Buffer) {
	var out bytes.Buffer
	a := &app{out: &out}
	a.ui = &ui{in: bufio.NewReader(strings.NewReader(input)), out: &out}
	a.ui.pass = func() (string, error) {
		line, err := a.ui.in.ReadString('\n')
		return strings.TrimRight(line, "\r\n"), err
	}
	return a, &out
}

func TestAskPortBusySuggestsNext(t *testing.T) {
	ln, err := net.Listen("tcp", ":0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	busy := ln.Addr().(*net.TCPAddr).Port
	a, out := testApp(itoa(busy) + "\n\n")
	p, ok := a.askPort("Порт", 1, nil)
	if !ok || p == busy || p == 0 {
		t.Fatalf("p=%d ok=%v", p, ok)
	}
	if !strings.Contains(out.String(), "занят") {
		t.Fatal(out.String())
	}
}

func TestNewPassword(t *testing.T) {
	a, _ := testApp("short\nlongenough1\nmismatch22\nlongenough1\nlongenough1\n")
	p, ok := a.ui.newPassword("Пароль")
	if !ok || p != "longenough1" {
		t.Fatalf("%q %v", p, ok)
	}
}

func TestConfirmWord(t *testing.T) {
	a, _ := testApp("сброс\nнет\n")
	if !a.ui.confirmWord("СБРОС") || a.ui.confirmWord("СБРОС") {
		t.Fatal("confirm logic")
	}
}

func TestBackupAndClear(t *testing.T) {
	dir := t.TempDir()
	db := filepath.Join(dir, "mqttmon.db")
	d, err := openDB(db)
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{"CREATE TABLE messages(a)", "CREATE TABLE topics(a)", "INSERT INTO messages VALUES (1)"} {
		if _, err := d.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	d.Close()
	dst := filepath.Join(dir, "b", "x.db")
	if err := backupDB(db, dst); err != nil {
		t.Fatal(err)
	}
	if len(listBackups(filepath.Join(dir, "b"))) != 1 {
		t.Fatal("backup not listed")
	}
	if err := clearHistory(db); err != nil {
		t.Fatal(err)
	}
	d, _ = openDB(db)
	defer d.Close()
	var n int
	d.QueryRow("SELECT count(*) FROM messages").Scan(&n)
	if n != 0 {
		t.Fatal("not cleared")
	}
}

func TestTailLines(t *testing.T) {
	p := filepath.Join(t.TempDir(), "l")
	os.WriteFile(p, []byte("1\n2\n3\n4\n"), 0o600)
	got, _ := tailLines(p, 2)
	if !reflect.DeepEqual(got, []string{"3", "4"}) {
		t.Fatal(got)
	}
}

func itoa(n int) string { return strconv.Itoa(n) }
