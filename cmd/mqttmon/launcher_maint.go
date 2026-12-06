package main

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/binary"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf16"
)

func removeDB(path string) error {
	for _, s := range []string{"", "-wal", "-shm"} {
		if err := os.Remove(path + s); err != nil && !os.IsNotExist(err) {
			return err
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func openDB(path string) (*sql.DB, error) {
	return sql.Open("sqlite", "file:"+path+"?_pragma=busy_timeout(10000)")
}

func backupDB(dbPath, dst string) error {
	if _, err := os.Stat(dbPath); err != nil {
		return fmt.Errorf("база данных ещё не создана")
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return err
	}
	db, err := openDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	_, err = db.ExecContext(ctx, "VACUUM INTO '"+strings.ReplaceAll(dst, "'", "''")+"'")
	return err
}

func clearHistory(dbPath string) error {
	db, err := openDB(dbPath)
	if err != nil {
		return err
	}
	defer db.Close()
	for _, q := range []string{"DELETE FROM messages", "DELETE FROM topics", "VACUUM"} {
		if _, err := db.Exec(q); err != nil {
			return err
		}
	}
	return nil
}

func listBackups(dir string) []string {
	m, _ := filepath.Glob(filepath.Join(dir, "*.db"))
	sort.Sort(sort.Reverse(sort.StringSlice(m)))
	return m
}

func tailLines(path string, n int) ([]string, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	ring := make([]string, 0, n)
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 1<<20), 1<<20)
	for sc.Scan() {
		if len(ring) == n {
			ring = ring[1:]
		}
		ring = append(ring, sc.Text())
	}
	return ring, sc.Err()
}

func (a *app) backupsDir() string { return filepath.Join(a.dataDir, "backups") }

func (a *app) maintenanceMenu() {
	for !a.ui.eof {
		a.frame("Обслуживание (для опытных пользователей)")
		a.showNotes()
		a.say("  1. Сделать резервную копию базы данных")
		a.say("  2. Восстановить базу из резервной копии")
		a.say("  3. Очистить историю показаний")
		a.say("  4. Полностью сбросить базу данных (удалит и пользователей)")
		a.say("  5. Открыть папку с данными")
		a.say("  6. Показать последние 50 строк журнала")
		a.say("  7. Переустановить симулятор (удалить его окружение Python)")
		a.say("  0. Назад")
		choice := a.ui.ask("Выберите пункт", "")
		a.act()
		switch choice {
		case "1":
			dst := filepath.Join(a.backupsDir(), "mqttmon-"+time.Now().Format("20060102-150405")+".db")
			if err := backupDB(a.dbPath(), dst); err != nil {
				a.bad("Не удалось сделать копию: " + err.Error())
			} else {
				a.good("Копия сохранена: " + dst)
			}
		case "2":
			a.restoreFlow()
		case "3":
			a.clearFlow()
		case "4":
			if a.resetFlow() {
				a.track = false
				return
			}
		case "5":
			if err := a.openFolder(a.dataDir); err != nil {
				a.warn("Не удалось открыть папку. Она находится здесь: " + a.dataDir)
			}
		case "6":
			lines, err := tailLines(a.logPath(), 50)
			if err != nil {
				a.warn("Журнал пока пуст.")
			}
			for _, l := range lines {
				a.say(l)
			}
		case "7":
			if !a.ui.yesNo("Удалить окружение симулятора? При следующем запуске оно будет создано заново", false) {
				break
			}
			if err := os.RemoveAll(newSimPaths(a.exeDir).venv); err != nil {
				a.bad("Не удалось удалить: " + err.Error())
			} else {
				a.good("Окружение удалено.")
			}
		case "0", "":
			a.track = false
			return
		default:
			a.warn("Нет такого пункта.")
		}
		a.settle()
	}
}

func (a *app) openFolder(dir string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("explorer", dir)
	case "darwin":
		cmd = exec.Command("open", dir)
	default:
		cmd = exec.Command("xdg-open", dir)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}

func (a *app) restoreFlow() {
	list := listBackups(a.backupsDir())
	if len(list) == 0 {
		a.warn("Резервных копий пока нет (папка " + a.backupsDir() + ").")
		return
	}
	for i, p := range list {
		a.say(fmt.Sprintf("  %d. %s", i+1, filepath.Base(p)))
	}
	n, err := strconv.Atoi(a.ui.ask("Номер копии (Enter — отмена)", ""))
	if err != nil || n < 1 || n > len(list) {
		return
	}
	if !a.ui.yesNo("Текущая база будет заменена выбранной копией. Продолжить", false) {
		return
	}
	was := a.isRunning()
	a.stopBroker()
	if _, err := os.Stat(a.dbPath()); err == nil {
		_ = copyFile(a.dbPath(), filepath.Join(a.backupsDir(), "before-restore-"+time.Now().Format("20060102-150405")+".db.bak"))
	}
	if err := removeDB(a.dbPath()); err != nil {
		a.bad("Не удалось заменить базу: файл занят (" + err.Error() + "). Закройте другие запущенные копии mqttmon, в том числе из автозапуска.")
		if was {
			_ = a.startBroker()
		}
		return
	}
	if err := copyFile(list[n-1], a.dbPath()); err != nil {
		a.bad("Не удалось восстановить: " + err.Error())
	} else {
		a.good("База восстановлена.")
	}
	if was {
		a.startAndReport()
	}
}

func (a *app) clearFlow() {
	if _, err := os.Stat(a.dbPath()); err != nil {
		a.warn("База данных ещё не создана.")
		return
	}
	a.warn("Будут удалены все сохранённые показания датчиков. Пользователи и настройки сохранятся.")
	if !a.ui.confirmWord("ОЧИСТИТЬ") {
		a.say("Отменено.")
		return
	}
	was := a.isRunning()
	a.stopBroker()
	if err := clearHistory(a.dbPath()); err != nil {
		a.bad("Не удалось очистить историю: " + err.Error())
	} else {
		a.good("История очищена.")
	}
	if was {
		a.startAndReport()
	}
}

func (a *app) resetFlow() bool {
	a.warn("Будет удалена ВСЯ база данных: история показаний, пользователи и устройства. Потребуется настроить программу заново.")
	if !a.ui.confirmWord("СБРОС") {
		a.say("Отменено.")
		return false
	}
	if a.ui.yesNo("Сначала сделать резервную копию", true) {
		dst := filepath.Join(a.backupsDir(), "mqttmon-"+time.Now().Format("20060102-150405")+".db")
		if err := backupDB(a.dbPath(), dst); err != nil {
			a.bad("Резервная копия не создана: " + err.Error() + ". Сброс отменён.")
			return false
		}
		a.good("Копия сохранена: " + dst)
	}
	a.stopBroker()
	if err := removeDB(a.dbPath()); err != nil {
		a.bad("Не удалось удалить базу: файл занят (" + err.Error() + "). Закройте другие запущенные копии mqttmon, в том числе из автозапуска, и повторите.")
		return false
	}
	_ = os.Remove(filepath.Join(a.dataDir, "initial_admin_password"))
	a.cfg = defaultLauncherConfig()
	a.pending = ""
	_ = os.Remove(a.cfgPath)
	a.good("База удалена. Запускаю мастер первой настройки.")
	if a.wizard() {
		a.startAndReport()
	}
	return true
}

func startupDir() string {
	return filepath.Join(os.Getenv("APPDATA"), "Microsoft", "Windows", "Start Menu", "Programs", "Startup")
}

func autostartFile() string { return filepath.Join(startupDir(), "mqttmon.vbs") }

func vbsContent(exe, cfgPath, workDir string) string {
	q := func(s string) string { return strings.ReplaceAll(s, `"`, `""`) }
	cmd := `"""` + q(exe) + `"" serve --launcher-config ""` + q(cfgPath) + `"""`
	return "Set sh = CreateObject(\"WScript.Shell\")\r\n" +
		"sh.CurrentDirectory = \"" + q(workDir) + "\"\r\n" +
		"sh.Run " + cmd + ", 0, False\r\n"
}

func utf16leBOM(s string) []byte {
	u := utf16.Encode([]rune(s))
	b := make([]byte, 2+2*len(u))
	b[0], b[1] = 0xFF, 0xFE
	for i, c := range u {
		binary.LittleEndian.PutUint16(b[2+2*i:], c)
	}
	return b
}

func (a *app) autostartMenu() {
	if runtime.GOOS != "windows" {
		a.say("")
		a.say("Автозапуск из программы поддерживается только в Windows. На других системах:")
		a.say("  Linux: создайте службу systemd (пример в docs/INSTALL.md) с командой")
		a.say("         " + filepath.Join(a.exeDir, "mqttmon") + " serve --launcher-config " + a.cfgPath)
		a.say("  macOS: добавьте такую же команду в «Объекты входа» или создайте launchd-агент.")
		return
	}
	file := autostartFile()
	_, err := os.Stat(file)
	on := err == nil
	a.say("")
	a.say("Автозапуск сейчас: " + yesNoRu(on))
	if on {
		if a.ui.yesNo("Убрать брокер из автозагрузки", false) {
			if err := os.Remove(file); err != nil {
				a.bad("Не удалось убрать: " + err.Error())
			} else {
				a.good("Автозапуск выключен.")
			}
		}
		return
	}
	a.say("Брокер будет тихо запускаться при входе в Windows (без окна) с текущими настройками.")
	if !a.ui.yesNo("Включить автозапуск", true) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		a.bad(err.Error())
		return
	}
	if err := os.MkdirAll(startupDir(), 0o755); err != nil {
		a.bad(err.Error())
		return
	}
	if err := os.WriteFile(file, utf16leBOM(vbsContent(exe, a.cfgPath, a.exeDir)), 0o644); err != nil {
		a.bad("Не удалось создать ярлык автозапуска: " + err.Error())
		return
	}
	a.good("Автозапуск включён: " + file)
	a.warn("Не запускайте одновременно сервис и это окно с теми же портами: при занятых портах второй экземпляр не стартует.")
}
