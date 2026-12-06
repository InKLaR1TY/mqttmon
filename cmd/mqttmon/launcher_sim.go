package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"
)

const pythonInstallerBase = "https://www.python.org/ftp/python/3.12.8/"

func pythonCandidates() [][]string {
	if runtime.GOOS == "windows" {
		c := [][]string{{"py", "-3"}, {"python"}, {"python3"}}
		for _, base := range []string{os.Getenv("LOCALAPPDATA"), os.Getenv("ProgramFiles")} {
			if base == "" {
				continue
			}
			pattern := filepath.Join(base, "Programs", "Python", "Python3*", "python.exe")
			if base == os.Getenv("ProgramFiles") {
				pattern = filepath.Join(base, "Python3*", "python.exe")
			}
			m, _ := filepath.Glob(pattern)
			for i := len(m) - 1; i >= 0; i-- {
				c = append(c, []string{m[i]})
			}
		}
		return c
	}
	return [][]string{{"python3"}, {"python"}}
}

func pythonUsable(cmd []string) bool {
	if _, err := exec.LookPath(cmd[0]); err != nil {
		if _, serr := os.Stat(cmd[0]); serr != nil {
			return false
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	args := append(append([]string{}, cmd[1:]...), "-c", "import sys, tkinter; sys.exit(0 if sys.version_info >= (3, 10) else 1)")
	return exec.CommandContext(ctx, cmd[0], args...).Run() == nil
}

func findPython(cands [][]string, usable func([]string) bool) []string {
	for _, c := range cands {
		if usable(c) {
			return c
		}
	}
	return nil
}

type simPaths struct {
	dir    string
	venv   string
	script string
	reqs   string
}

func newSimPaths(exeDir string) simPaths {
	d := filepath.Join(exeDir, "simulator")
	return simPaths{dir: d, venv: filepath.Join(d, ".venv"), script: filepath.Join(d, "sensor_simulator.py"), reqs: filepath.Join(d, "requirements.txt")}
}

func (p simPaths) venvPython(gui bool) string {
	if runtime.GOOS == "windows" {
		name := "python.exe"
		if gui {
			name = "pythonw.exe"
		}
		return filepath.Join(p.venv, "Scripts", name)
	}
	return filepath.Join(p.venv, "bin", "python")
}

func (a *app) ensurePython() ([]string, error) {
	py := findPython(pythonCandidates(), pythonUsable)
	if py != nil {
		return py, nil
	}
	a.say("")
	a.warn("Python 3.10 или новее (с модулем tkinter) не найден.")
	switch runtime.GOOS {
	case "windows":
		if !a.ui.yesNo("Установить Python автоматически? Потребуется около 1-2 минут", true) {
			return nil, errors.New("Python не установлен: скачайте его с https://www.python.org/downloads/ (отметьте Add Python to PATH)")
		}
		if err := a.installPythonWindows(); err != nil {
			return nil, err
		}
		py = findPython(pythonCandidates(), pythonUsable)
		if py == nil {
			return nil, errors.New("Python установлен, но найти его не удалось: закройте это окно, откройте программу снова и повторите запуск симулятора")
		}
		return py, nil
	case "darwin":
		return nil, errors.New("установите Python командой: brew install python@3.12 python-tk@3.12")
	default:
		return nil, errors.New("установите Python и tkinter, например: sudo apt install python3 python3-venv python3-tk")
	}
}

func (a *app) installPythonWindows() error {
	if _, err := exec.LookPath("winget"); err == nil {
		a.say("Устанавливаю Python через winget...")
		cmd := exec.Command("winget", "install", "-e", "--id", "Python.Python.3.12", "--scope", "user",
			"--accept-package-agreements", "--accept-source-agreements")
		cmd.Stdout, cmd.Stderr, cmd.Stdin = a.out, a.out, nil
		if err := cmd.Run(); err == nil {
			return nil
		}
		a.warn("winget не справился, скачиваю установщик с python.org...")
	}
	name := "python-3.12.8-amd64.exe"
	if runtime.GOARCH == "arm64" {
		name = "python-3.12.8-arm64.exe"
	}
	dst := filepath.Join(os.TempDir(), name)
	a.say("Скачиваю " + pythonInstallerBase + name)
	if err := downloadFile(pythonInstallerBase+name, dst); err != nil {
		return fmt.Errorf("не удалось скачать установщик Python: %w", err)
	}
	defer os.Remove(dst)
	a.say("Запускаю тихую установку Python...")
	cmd := exec.Command(dst, "/quiet", "InstallAllUsers=0", "PrependPath=1", "Include_tcltk=1", "Include_launcher=1")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("установщик Python завершился с ошибкой: %w", err)
	}
	return nil
}

func downloadFile(url, dst string) error {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HTTP %d", resp.StatusCode)
	}
	f, err := os.Create(dst)
	if err != nil {
		return err
	}
	if _, err := io.Copy(f, resp.Body); err != nil {
		f.Close()
		return err
	}
	return f.Close()
}

func (a *app) launchSimulator() error {
	sp := newSimPaths(a.exeDir)
	if _, err := os.Stat(sp.script); err != nil {
		return fmt.Errorf("не найдена программа симулятора %s (папка simulator должна лежать рядом с mqttmon)", sp.script)
	}
	if runtime.GOOS == "linux" && os.Getenv("DISPLAY") == "" && os.Getenv("WAYLAND_DISPLAY") == "" {
		return errors.New("симулятору нужен графический рабочий стол, а он не обнаружен")
	}
	if _, err := os.Stat(sp.venvPython(false)); err != nil {
		py, err := a.ensurePython()
		if err != nil {
			return err
		}
		a.say("Создаю окружение симулятора (один раз)...")
		args := append(append([]string{}, py[1:]...), "-m", "venv", sp.venv)
		cmd := exec.Command(py[0], args...)
		cmd.Stdout, cmd.Stderr = a.out, a.out
		if err := cmd.Run(); err != nil {
			os.RemoveAll(sp.venv)
			return fmt.Errorf("не удалось создать окружение Python: %w (на Linux может помочь sudo apt install python3-venv)", err)
		}
	}
	probe := exec.Command(sp.venvPython(false), "-c", "import paho.mqtt.client")
	if probe.Run() != nil {
		a.say("Устанавливаю зависимости симулятора (paho-mqtt)...")
		cmd := exec.Command(sp.venvPython(false), "-m", "pip", "install", "--disable-pip-version-check", "-r", sp.reqs)
		cmd.Stdout, cmd.Stderr = a.out, a.out
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("не удалось установить paho-mqtt (нужен доступ в интернет): %w", err)
		}
	}
	logPath := filepath.Join(a.logDir(), "simulator.log")
	cmd := exec.Command(sp.venvPython(true), "sensor_simulator.py")
	cmd.Dir = sp.dir
	cmd.Env = append(os.Environ(), "MQTTMON_SIM_HOST=localhost", "MQTTMON_SIM_PORT="+strconv.Itoa(a.cfg.MQTTPort), "MQTTMON_SIM_LOG="+logPath, "PYTHONIOENCODING=utf-8")
	if runtime.GOOS != "windows" {
		if lf, err := os.OpenFile(logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
			defer lf.Close()
			cmd.Stdout, cmd.Stderr = lf, lf
		}
	}
	detachProcess(cmd)
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("не удалось запустить симулятор: %w", err)
	}
	exited := make(chan error, 1)
	go func() { exited <- cmd.Wait() }()
	select {
	case <-exited:
		msg := "симулятор закрылся сразу после запуска"
		if lines, err := tailLines(logPath, 8); err == nil && len(lines) > 0 {
			msg += ":\n  " + strings.Join(lines, "\n  ")
		}
		return errors.New(msg)
	case <-time.After(2 * time.Second):
	}
	return nil
}
