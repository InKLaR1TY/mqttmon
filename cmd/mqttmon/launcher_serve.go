package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/mattn/go-isatty"
)

func isTerminal(f *os.File) bool {
	fd := f.Fd()
	return isatty.IsTerminal(fd) || isatty.IsCygwinTerminal(fd)
}

func splitLauncherConfigFlag(args []string) (string, []string) {
	var path string
	rest := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "--launcher-config" || a == "-launcher-config":
			if i+1 < len(args) {
				path = args[i+1]
				i++
			}
		case strings.HasPrefix(a, "--launcher-config="):
			path = strings.TrimPrefix(a, "--launcher-config=")
		default:
			rest = append(rest, a)
		}
	}
	return path, rest
}

func applyLauncherConfig(args []string) ([]string, func(), error) {
	path, rest := splitLauncherConfigFlag(args)
	if path == "" {
		return rest, func() {}, nil
	}
	lc, err := loadLauncherConfig(path)
	if err != nil {
		return nil, nil, err
	}
	if !lc.Configured {
		return nil, nil, fmt.Errorf("%s: программа ещё не настроена, сначала запустите mqttmon без параметров", path)
	}
	dataDir := filepath.Dir(path)
	logDir := filepath.Join(dataDir, "logs")
	if err := os.MkdirAll(logDir, 0o700); err != nil {
		return nil, nil, err
	}
	logPath := filepath.Join(logDir, "mqttmon.log")
	rotateLog(logPath, 5<<20)
	lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return nil, nil, err
	}
	os.Stdout = lf
	return append(lc.serverArgs(dataDir, ""), rest...), func() { lf.Close() }, nil
}
