package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"github.com/InKLaR1TY/mqttmon/internal/auth"
	"github.com/InKLaR1TY/mqttmon/internal/broker"
)

type ui struct {
	in    *bufio.Reader
	out   io.Writer
	color bool
	pass  func() (string, error)
	eof   bool
}

func (u *ui) paint(code, s string) string {
	if !u.color {
		return s
	}
	return "\x1b[" + code + "m" + s + "\x1b[0m"
}

func (u *ui) ask(prompt, def string) string {
	if def != "" {
		fmt.Fprintf(u.out, "%s [%s]: ", prompt, def)
	} else {
		fmt.Fprintf(u.out, "%s: ", prompt)
	}
	line, err := u.in.ReadString('\n')
	if err != nil && line == "" {
		u.eof = true
		return def
	}
	line = strings.TrimSpace(line)
	if line == "" {
		return def
	}
	return line
}

func (u *ui) yesNo(prompt string, def bool) bool {
	hint := "д/Н"
	if def {
		hint = "Д/н"
	}
	for {
		fmt.Fprintf(u.out, "%s [%s]: ", prompt, hint)
		line, err := u.in.ReadString('\n')
		if err != nil && line == "" {
			u.eof = true
			return false
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "":
			return def
		case "д", "да", "y", "yes", "l":
			return true
		case "н", "нет", "n", "no", "т":
			return false
		}
	}
}

func (u *ui) confirmWord(word string) bool {
	fmt.Fprintf(u.out, "Для подтверждения введите слово %s: ", word)
	line, err := u.in.ReadString('\n')
	if err != nil && line == "" {
		u.eof = true
		return false
	}
	return strings.EqualFold(strings.TrimSpace(line), word)
}

func (u *ui) readSecret(prompt string) (string, error) {
	fmt.Fprint(u.out, prompt)
	s, err := u.pass()
	fmt.Fprintln(u.out)
	return s, err
}

func (u *ui) newPassword(prompt string) (string, bool) {
	for i := 0; i < 5; i++ {
		p1, err := u.readSecret(prompt + " (не короче 8 символов, ввод не отображается): ")
		if err != nil {
			u.eof = true
			return "", false
		}
		if err := auth.ValidatePassword(p1); err != nil {
			fmt.Fprintln(u.out, u.paint("33", "Пароль не подходит: "+err.Error()))
			continue
		}
		p2, err := u.readSecret("Повторите пароль: ")
		if err != nil {
			u.eof = true
			return "", false
		}
		if p1 != p2 {
			fmt.Fprintln(u.out, u.paint("33", "Пароли не совпали, попробуйте ещё раз."))
			continue
		}
		return p1, true
	}
	return "", false
}

type brokerProc struct {
	cancel  context.CancelFunc
	stopped chan struct{}
	err     error
}

type app struct {
	ui       *ui
	out      io.Writer
	exeDir   string
	dataDir  string
	cfgPath  string
	cfg      launcherConfig
	pending  string
	mu       sync.Mutex
	proc     *brokerProc
	logFile  *os.File
	restore  func()
	noPause  bool
	openOnce func(string) error
	screen   bool
	inAlt    bool
	track    bool
	notes    []string
}

func (a *app) line(s string) {
	fmt.Fprintln(a.out, s)
	if a.track {
		a.notes = append(a.notes, s)
	}
}

func (a *app) say(s string)  { a.line(s) }
func (a *app) warn(s string) { a.line(a.ui.paint("33", s)) }
func (a *app) bad(s string)  { a.line(a.ui.paint("31", s)) }
func (a *app) good(s string) { a.line(a.ui.paint("32", s)) }
func (a *app) head(s string) { a.line(a.ui.paint("1;36", s)) }

func (a *app) enterScreen() {
	if a.screen && !a.inAlt {
		fmt.Fprint(a.out, "\x1b[?1049h\x1b[H\x1b[2J")
		a.inAlt = true
	}
}

func (a *app) leaveScreen() {
	if a.inAlt {
		fmt.Fprint(a.out, "\x1b[?1049l")
		a.inAlt = false
	}
}

func (a *app) frame(title string) {
	a.track = false
	if a.screen {
		fmt.Fprint(a.out, "\x1b[H\x1b[2J\x1b[3J")
		a.banner()
	} else {
		a.say("")
	}
	if title != "" {
		a.head(title)
	}
}

func (a *app) showNotes() {
	if len(a.notes) == 0 {
		return
	}
	notes := a.notes
	a.notes = nil
	a.track = false
	for _, n := range notes {
		a.line(n)
	}
	a.line("")
}

func (a *app) act() {
	a.notes = nil
	a.track = a.screen
}

func (a *app) settle() {
	if a.screen && len(a.notes) > 8 && !a.ui.eof {
		a.track = false
		fmt.Fprint(a.out, a.ui.paint("2", "Нажмите Enter, чтобы вернуться в меню..."))
		_, _ = a.ui.in.ReadString('\n')
		a.notes = nil
	}
	a.track = false
}

func (a *app) logDir() string  { return filepath.Join(a.dataDir, "logs") }
func (a *app) logPath() string { return filepath.Join(a.logDir(), "mqttmon.log") }
func (a *app) dbPath() string  { return filepath.Join(a.dataDir, "mqttmon.db") }

func (a *app) isRunning() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.proc == nil {
		return false
	}
	select {
	case <-a.proc.stopped:
		return false
	default:
		return true
	}
}

func hasServerEnv() bool {
	for _, e := range os.Environ() {
		if strings.HasPrefix(e, "MQTTMON_") {
			return true
		}
	}
	return false
}

func shouldLaunchConsole(args []string, stdinTTY, stdoutTTY, serverEnv bool) bool {
	if len(args) > 0 {
		return args[0] == "console"
	}
	return stdinTTY && stdoutTTY && !serverEnv
}

func exeDirectory() string {
	exe, err := os.Executable()
	if err != nil {
		wd, _ := os.Getwd()
		return wd
	}
	if r, err := filepath.EvalSymlinks(exe); err == nil {
		exe = r
	}
	return filepath.Dir(exe)
}

func runLauncher(args []string) int {
	exeDir := exeDirectory()
	for i := 0; i < len(args); i++ {
		if args[i] == "--home" && i+1 < len(args) {
			exeDir = args[i+1]
			i++
		}
	}
	color := prepareConsole()
	if !isTerminal(os.Stdin) {
		fmt.Fprintln(os.Stderr, "Нет интерактивной консоли: запустите mqttmon двойным щелчком или из терминала. Для фонового режима используйте `mqttmon serve`.")
	}
	a := &app{out: os.Stdout, exeDir: exeDir, screen: color && isTerminal(os.Stdout) && isTerminal(os.Stdin)}
	a.dataDir = filepath.Join(exeDir, "mqttmon-data")
	a.cfgPath = filepath.Join(a.dataDir, "launcher.json")
	a.openOnce = openURL
	a.ui = &ui{in: bufio.NewReader(os.Stdin), out: os.Stdout, color: color}
	a.ui.pass = func() (string, error) {
		fd := int(os.Stdin.Fd())
		if !term.IsTerminal(fd) {
			line, err := a.ui.in.ReadString('\n')
			if err != nil && line == "" {
				return "", err
			}
			return strings.TrimRight(line, "\r\n"), nil
		}
		st, err := term.GetState(fd)
		if err == nil {
			a.restore = func() { _ = term.Restore(fd, st) }
		}
		b, err := term.ReadPassword(fd)
		a.restore = nil
		return string(b), err
	}

	err := a.safeRun()
	a.leaveScreen()
	if err != nil {
		a.bad("Ошибка: " + err.Error())
		a.pause()
		return 1
	}
	return 0
}

func (a *app) safeRun() (err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("внутренняя ошибка: %v", r)
		}
	}()
	return a.run()
}

func (a *app) pause() {
	if a.noPause {
		return
	}
	fmt.Fprint(a.out, "Нажмите Enter, чтобы закрыть окно...")
	_, _ = a.ui.in.ReadString('\n')
}

func (a *app) run() error {
	if err := os.MkdirAll(a.logDir(), 0o700); err != nil {
		return fmt.Errorf("не удалось создать папку данных %s: %w", a.dataDir, err)
	}
	rotateLog(a.logPath(), 5<<20)
	lf, err := os.OpenFile(a.logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return fmt.Errorf("не удалось открыть журнал: %w", err)
	}
	a.logFile = lf
	os.Stdout = lf
	defer lf.Close()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		if a.restore != nil {
			a.restore()
		}
		a.track = false
		a.leaveScreen()
		fmt.Fprintln(a.out)
		a.say("Останавливаю брокер и выхожу...")
		a.stopBroker()
		os.Exit(0)
	}()

	cfg, err := loadLauncherConfig(a.cfgPath)
	if err != nil {
		a.warn("Файл настроек повреждён и будет создан заново: " + err.Error())
		cfg = defaultLauncherConfig()
	}
	a.cfg = cfg

	a.enterScreen()
	a.banner()
	if !a.cfg.Configured {
		if !a.wizard() {
			return nil
		}
	} else if !a.cfg.AdminPasswordSet {
		a.say("Нужно заново задать пароль администратора.")
		p, ok := a.ui.newPassword("Пароль для пользователя " + a.cfg.AdminUser)
		if !ok {
			return nil
		}
		a.pending = p
	}
	a.act()
	a.startAndReport()
	a.mainMenu()
	a.track = false
	a.leaveScreen()
	a.stopBroker()
	return nil
}

func rotateLog(path string, max int64) {
	if st, err := os.Stat(path); err == nil && st.Size() > max {
		_ = os.Remove(path + ".1")
		_ = os.Rename(path, path+".1")
	}
}

func (a *app) banner() {
	a.say("")
	a.head("============================================================")
	a.head("  mqttmon " + broker.Version + " — MQTT-брокер с веб-панелью мониторинга")
	a.head("============================================================")
}

func (a *app) askPort(label string, def int, avoid map[int]bool) (int, bool) {
	for !a.ui.eof {
		s := a.ui.ask(label, strconv.Itoa(def))
		p, err := strconv.Atoi(s)
		if err != nil || p < 1 || p > 65535 {
			a.warn("Введите число от 1 до 65535.")
			continue
		}
		if avoid[p] {
			a.warn("Этот порт уже выбран для другой службы.")
			continue
		}
		if portFree(p) {
			return p, true
		}
		next := nextFreePort(p+1, portFree, avoid)
		a.warn(fmt.Sprintf("Порт %d занят. Обычно его занимает другой MQTT-брокер (например, Mosquitto), Docker-контейнер или другая программа.", p))
		if next != 0 && a.ui.yesNo(fmt.Sprintf("Использовать свободный порт %d", next), true) {
			return next, true
		}
	}
	return 0, false
}

func (a *app) wizard() bool {
	a.frame("Первая настройка")
	a.say("Это первый запуск. Давайте быстро всё настроим — понадобится ответить на несколько вопросов.")
	a.say("Если не уверены, просто нажимайте Enter: значения по умолчанию подходят в большинстве случаев.")
	a.say("")
	if _, err := os.Stat(a.dbPath()); err == nil {
		a.warn("В папке данных найдена база от прошлой установки.")
		if a.ui.yesNo("Удалить её и начать с чистого листа", false) {
			if err := removeDB(a.dbPath()); err != nil {
				a.bad("Не удалось удалить старую базу: " + err.Error())
			}
			_ = os.Remove(filepath.Join(a.dataDir, "initial_admin_password"))
		} else {
			a.say("Старая база сохранена. Если введёте новый логин, будет создан ещё один администратор.")
		}
	}
	cfg := defaultLauncherConfig()
	cfg.AdminUser = a.ui.ask("Логин администратора панели", "admin")
	if a.ui.eof {
		return false
	}
	pw, ok := a.ui.newPassword("Пароль администратора")
	if !ok {
		return false
	}
	a.say("")
	mp, ok := a.askPort("Порт MQTT (на него подключаются датчики)", defaultMQTTPort, nil)
	if !ok {
		return false
	}
	hp, ok := a.askPort("Порт веб-панели (адрес в браузере)", defaultHTTPPort, map[int]bool{mp: true})
	if !ok {
		return false
	}
	cfg.MQTTPort, cfg.HTTPPort = mp, hp
	a.say("")
	cfg.PanelFromNetwork = a.ui.yesNo("Открыть веб-панель для других устройств в вашей сети (телефон, второй компьютер)", false)
	if cfg.PanelFromNetwork {
		a.warn("Панель работает по HTTP без шифрования: включайте это только в доверенной домашней или офисной сети.")
	}
	a.act()
	if runtime.GOOS == "windows" {
		a.warn("ВАЖНО: при первом запуске Windows покажет окно брандмауэра. Нажмите «Разрешить доступ»,")
		a.warn("иначе датчики с других устройств в сети не смогут подключиться к брокеру.")
		a.say("")
	}
	cfg.Configured = true
	a.cfg = cfg
	a.pending = pw
	if err := saveLauncherConfig(a.cfgPath, a.cfg); err != nil {
		a.bad("Не удалось сохранить настройки: " + err.Error())
	}
	return true
}

func (a *app) startBroker() error {
	if a.isRunning() {
		return nil
	}
	for _, p := range []int{a.cfg.MQTTPort, a.cfg.HTTPPort} {
		if !portFree(p) {
			return fmt.Errorf("порт %d занят другой программой (возможно, Mosquitto или Docker); измените порты в пункте «Настройки»", p)
		}
	}
	cfg, err := parseConfig(a.cfg.serverArgs(a.dataDir, a.pending))
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	proc := &brokerProc{cancel: cancel, stopped: make(chan struct{})}
	go func() {
		proc.err = run(ctx, cfg)
		close(proc.stopped)
	}()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case <-proc.stopped:
			cancel()
			if proc.err != nil {
				return proc.err
			}
			return errors.New("брокер остановился сразу после запуска, см. журнал")
		case <-time.After(150 * time.Millisecond):
		}
		if brokerReady(a.cfg.MQTTPort, a.cfg.HTTPPort) {
			a.mu.Lock()
			a.proc = proc
			a.mu.Unlock()
			if a.pending != "" {
				a.cfg.AdminPasswordSet = true
				a.pending = ""
				_ = saveLauncherConfig(a.cfgPath, a.cfg)
			}
			return nil
		}
	}
	proc.cancel()
	<-proc.stopped
	return errors.New("брокер не запустился за 15 секунд, см. журнал")
}

func brokerReady(mqttPort, httpPort int) bool {
	c, err := net.DialTimeout("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(mqttPort)), time.Second)
	if err != nil {
		return false
	}
	c.Close()
	cl := &http.Client{Timeout: 2 * time.Second}
	resp, err := cl.Get("http://127.0.0.1:" + strconv.Itoa(httpPort) + "/healthz")
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func (a *app) stopBroker() {
	a.mu.Lock()
	p := a.proc
	a.proc = nil
	a.mu.Unlock()
	if p == nil {
		return
	}
	p.cancel()
	select {
	case <-p.stopped:
	case <-time.After(10 * time.Second):
	}
}

func (a *app) startAndReport() bool {
	a.say("Запускаю брокер...")
	if err := a.startBroker(); err != nil {
		a.bad("Не удалось запустить брокер: " + err.Error())
		return false
	}
	a.good("Брокер запущен.")
	a.say("Веб-панель: " + a.panelURL() + "   (логин: " + a.cfg.AdminUser + ")")
	return true
}

func (a *app) restartIfRunning() {
	if !a.isRunning() {
		return
	}
	a.say("Перезапускаю брокер, чтобы применить изменения...")
	a.stopBroker()
	a.startAndReport()
}

func (a *app) panelURL() string {
	return "http://localhost:" + strconv.Itoa(a.cfg.HTTPPort)
}

func (a *app) mqttEndpoints() []string {
	var out []string
	for _, ip := range lanAddresses() {
		out = append(out, net.JoinHostPort(ip, strconv.Itoa(a.cfg.MQTTPort)))
	}
	return out
}

func (a *app) status() {
	a.head("------------------------------------------------------------")
	if a.isRunning() {
		a.say("Брокер:        " + a.ui.paint("1;32", "ЗАПУЩЕН"))
	} else {
		a.say("Брокер:        " + a.ui.paint("1;31", "остановлен"))
	}
	a.say("Веб-панель:    " + a.panelURL())
	if a.cfg.PanelFromNetwork {
		for _, ip := range lanAddresses() {
			a.say("                http://" + net.JoinHostPort(ip, strconv.Itoa(a.cfg.HTTPPort)) + "  (из сети)")
		}
	}
	a.say("MQTT:          localhost:" + strconv.Itoa(a.cfg.MQTTPort) + "  (на этом компьютере)")
	for _, e := range a.mqttEndpoints() {
		a.say("               " + e + "  (для датчиков в сети)")
	}
	a.head("------------------------------------------------------------")
}

func (a *app) mainMenu() {
	for !a.ui.eof {
		a.frame("")
		a.status()
		a.showNotes()
		toggle := "Запустить брокер"
		if a.isRunning() {
			toggle = "Остановить брокер"
		}
		a.say("  1. " + toggle)
		a.say("  2. Открыть веб-панель в браузере")
		a.say("  3. Запустить симулятор датчиков")
		a.say("  4. Как подключить датчик (адреса и порт)")
		a.say("  5. Настройки")
		a.say("  6. Обслуживание (резервные копии, сброс базы, журнал)")
		a.say("  7. Автозапуск вместе с Windows")
		a.say("  0. Выход")
		choice := a.ui.ask("Выберите пункт", "")
		a.act()
		switch choice {
		case "1":
			if a.isRunning() {
				a.stopBroker()
				a.say("Брокер остановлен.")
			} else {
				a.startAndReport()
			}
		case "2":
			if !a.isRunning() {
				a.warn("Брокер остановлен, панель не откроется. Сначала запустите его (пункт 1).")
				break
			}
			if err := a.openOnce(a.panelURL()); err != nil {
				a.warn("Не удалось открыть браузер сам. Откройте вручную адрес: " + a.panelURL())
			}
		case "3":
			a.simulatorFlow()
		case "4":
			a.connectionInfo()
		case "5":
			a.settingsMenu()
		case "6":
			a.maintenanceMenu()
		case "7":
			a.autostartMenu()
		case "0", "q", "в":
			return
		case "":
		default:
			a.warn("Нет такого пункта.")
		}
		a.settle()
	}
}

func (a *app) simulatorFlow() {
	if !a.isRunning() {
		a.warn("Брокер остановлен. Запустите его (пункт 1), иначе симулятору не к чему подключаться.")
		return
	}
	a.say("")
	a.say("В окне симулятора укажите:")
	a.say("  адрес: localhost, порт: " + strconv.Itoa(a.cfg.MQTTPort) + " (они подставятся сами)")
	a.say("  логин и пароль устройства: создайте их в веб-панели мастером «Подключить устройство»")
	a.say("  (панель покажет готовые параметры подключения).")
	a.say("")
	if err := a.launchSimulator(); err != nil {
		a.bad("Симулятор не запущен: " + err.Error())
		return
	}
	a.good("Окно симулятора открыто.")
}

func (a *app) connectionInfo() {
	a.say("")
	a.head("Как подключить датчик")
	a.say("  Порт MQTT:       " + strconv.Itoa(a.cfg.MQTTPort))
	a.say("  На этом ПК:      localhost")
	ips := lanAddresses()
	if len(ips) == 0 {
		a.say("  В сети:          сетевые адреса не найдены (нет подключения к сети)")
	}
	for _, ip := range ips {
		a.say("  В сети:          " + ip)
	}
	a.say("")
	a.say("  Логин и пароль датчика создаются в веб-панели мастером «Подключить устройство»:")
	a.say("  панель сама покажет адрес, порт, логин, пароль и примеры настройки.")
	a.say("  Учётную запись администратора (" + a.cfg.AdminUser + ") для датчиков использовать не нужно.")
	if runtime.GOOS == "windows" {
		a.say("  Если датчик в сети не подключается — проверьте, что в окне брандмауэра Windows был нажат «Разрешить доступ».")
	}
}

func (a *app) settingsMenu() {
	for !a.ui.eof {
		a.frame("Настройки")
		a.showNotes()
		a.say("  1. Порт MQTT:                       " + strconv.Itoa(a.cfg.MQTTPort))
		a.say("  2. Порт веб-панели:                 " + strconv.Itoa(a.cfg.HTTPPort))
		a.say("  3. Панель доступна из сети:         " + yesNoRu(a.cfg.PanelFromNetwork))
		a.say("  4. Срок хранения истории (дней):    " + retentionText(a.cfg.RetentionDays))
		a.say("  5. Сменить пароль администратора")
		a.say("  0. Назад")
		changed := false
		choice := a.ui.ask("Выберите пункт", "")
		a.act()
		switch choice {
		case "1":
			changed = a.changePort(&a.cfg.MQTTPort, a.cfg.HTTPPort, "Новый порт MQTT")
		case "2":
			changed = a.changePort(&a.cfg.HTTPPort, a.cfg.MQTTPort, "Новый порт веб-панели")
		case "3":
			a.cfg.PanelFromNetwork = !a.cfg.PanelFromNetwork
			changed = true
			if a.cfg.PanelFromNetwork {
				a.warn("Панель открыта для сети по HTTP без шифрования: используйте только в доверенной сети.")
			}
		case "4":
			s := a.ui.ask("Сколько дней хранить историю (0 — бессрочно)", strconv.Itoa(a.cfg.RetentionDays))
			n, err := strconv.Atoi(s)
			if err != nil || n < 0 {
				a.warn("Нужно целое число 0 или больше.")
			} else if n != a.cfg.RetentionDays {
				a.cfg.RetentionDays = n
				changed = true
			}
		case "5":
			p, ok := a.ui.newPassword("Новый пароль для пользователя " + a.cfg.AdminUser)
			if !ok {
				break
			}
			a.pending = p
			a.cfg.AdminPasswordSet = false
			_ = saveLauncherConfig(a.cfgPath, a.cfg)
			if a.isRunning() {
				a.restartIfRunning()
			} else {
				a.say("Пароль будет применён при следующем запуске брокера.")
			}
		case "0", "":
			a.track = false
			return
		default:
			a.warn("Нет такого пункта.")
		}
		if changed {
			if err := saveLauncherConfig(a.cfgPath, a.cfg); err != nil {
				a.bad("Не удалось сохранить настройки: " + err.Error())
			}
			a.restartIfRunning()
		}
		a.settle()
	}
}

func (a *app) changePort(target *int, other int, label string) bool {
	old := *target
	running := a.isRunning()
	if running {
		a.stopBroker()
	}
	p, ok := a.askPort(label, old, map[int]bool{other: true})
	if ok {
		*target = p
		_ = saveLauncherConfig(a.cfgPath, a.cfg)
	}
	if running {
		a.startAndReport()
	}
	return false
}

func yesNoRu(b bool) string {
	if b {
		return "да"
	}
	return "нет"
}

func retentionText(d int) string {
	if d == 0 {
		return "бессрочно"
	}
	return strconv.Itoa(d)
}

func openURL(url string) error {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	go cmd.Wait()
	return nil
}
