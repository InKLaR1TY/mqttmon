package main

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"sort"
	"strconv"
)

const (
	defaultMQTTPort = 1883
	defaultHTTPPort = 8080
	defaultRetain   = 30
)

type launcherConfig struct {
	Configured       bool   `json:"configured"`
	AdminUser        string `json:"admin_user"`
	AdminPasswordSet bool   `json:"admin_password_set"`
	MQTTPort         int    `json:"mqtt_port"`
	HTTPPort         int    `json:"http_port"`
	PanelFromNetwork bool   `json:"panel_from_network"`
	RetentionDays    int    `json:"retention_days"`
}

func defaultLauncherConfig() launcherConfig {
	return launcherConfig{
		AdminUser:     "admin",
		MQTTPort:      defaultMQTTPort,
		HTTPPort:      defaultHTTPPort,
		RetentionDays: defaultRetain,
	}
}

func loadLauncherConfig(path string) (launcherConfig, error) {
	c := defaultLauncherConfig()
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return c, nil
		}
		return c, err
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return defaultLauncherConfig(), fmt.Errorf("%s: %w", path, err)
	}
	if c.AdminUser == "" {
		c.AdminUser = "admin"
	}
	if c.MQTTPort <= 0 || c.MQTTPort > 65535 {
		c.MQTTPort = defaultMQTTPort
	}
	if c.HTTPPort <= 0 || c.HTTPPort > 65535 {
		c.HTTPPort = defaultHTTPPort
	}
	if c.RetentionDays < 0 {
		c.RetentionDays = defaultRetain
	}
	return c, nil
}

func saveLauncherConfig(path string, c launcherConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func (c launcherConfig) httpAddr() string {
	if c.PanelFromNetwork {
		return ":" + strconv.Itoa(c.HTTPPort)
	}
	return "127.0.0.1:" + strconv.Itoa(c.HTTPPort)
}

func (c launcherConfig) serverArgs(dataDir, password string) []string {
	args := []string{
		"--mqtt-addr", ":" + strconv.Itoa(c.MQTTPort),
		"--http-addr", c.httpAddr(),
		"--data-dir", dataDir,
		"--retention-days", strconv.Itoa(c.RetentionDays),
		"--admin-user", c.AdminUser,
		"--log-format", "text",
	}
	if password != "" {
		args = append(args, "--admin-password", password)
	}
	return args
}

func portFree(port int) bool {
	ln, err := net.Listen("tcp", ":"+strconv.Itoa(port))
	if err != nil {
		return false
	}
	ln.Close()
	return true
}

func nextFreePort(start int, free func(int) bool, skip map[int]bool) int {
	for p := start; p <= 65535; p++ {
		if skip[p] {
			continue
		}
		if free(p) {
			return p
		}
	}
	return 0
}

func lanAddresses() []string {
	var out []string
	ifaces, err := net.Interfaces()
	if err != nil {
		return nil
	}
	for _, ifc := range ifaces {
		if ifc.Flags&net.FlagUp == 0 || ifc.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, err := ifc.Addrs()
		if err != nil {
			continue
		}
		for _, a := range addrs {
			ipn, ok := a.(*net.IPNet)
			if !ok {
				continue
			}
			ip := ipn.IP.To4()
			if ip == nil || ip.IsLinkLocalUnicast() || ip.IsLoopback() {
				continue
			}
			out = append(out, ip.String())
		}
	}
	sort.Strings(out)
	return out
}
