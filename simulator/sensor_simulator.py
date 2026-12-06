from __future__ import annotations

import os
import queue
import sys
import threading
import tkinter as tk
import tkinter.font as tkfont
from collections import deque
from datetime import datetime
from tkinter import messagebox, simpledialog, ttk

from device import (
    CONNECTING,
    ERROR,
    IDLE,
    LOST,
    ONLINE,
    Device,
    DeviceConfig,
    Engine,
    Event,
    validate_name,
)
from model import BINARY, LIMITS, METRIC_TITLES, TEMPLATE_CONTROLS, TEMPLATES, UNITS
from storage import STORE_PATH, apply_conditions, load_devices, save_devices

BG = "#14181d"
PANEL = "#1c2128"
CARD = "#232a33"
BORDER = "#2f3843"
FG = "#e6eaf0"
MUTED = "#8b97a7"
ACCENT = "#4c9aff"
OK = "#3fb950"
WARN = "#d6a21f"
BAD = "#f2574d"
GRAY = "#5f6b7a"

DIRECTION_COLORS = {
    "→ PUBLISH": "#6cb2ff",
    "← КОМАНДА": "#56d364",
    "ИТОГ": "#9be9a8",
    "→ CONNECT": "#c297ff",
    "← CONNACK": "#c297ff",
    "→ SUBSCRIBE": "#c297ff",
    "← SUBACK": "#c297ff",
    "→ DISCONNECT": "#f0a35e",
    "ОШИБКА": BAD,
}

CONTROLS = {
    "outdoor_temp": {"type": "scale", "label": "Температура снаружи", "lo": -30, "hi": 40, "unit": "°C"},
    "heater": {"type": "check", "label": "Обогреватель включён"},
    "window_open": {"type": "check", "label": "Окно открыто"},
    "fan": {"type": "check", "label": "Вентиляция включена"},
    "people": {"type": "scale", "label": "Людей в комнате", "lo": 0, "hi": 10, "unit": ""},
    "watering": {"type": "check", "label": "Полив включён"},
    "daylight": {"type": "scale", "label": "Освещённость (время суток)", "lo": 0, "hi": 100, "unit": "%"},
    "leak": {"type": "toggle", "on": "Устранить протечку", "off": "Устроить протечку"},
    "door_open": {"type": "toggle", "on": "Закрыть дверь", "off": "Открыть дверь"},
    "battery_drain": {"type": "scale", "label": "Ускорение разряда батареи", "lo": 1, "hi": 100, "unit": "×"},
    "replace_battery": {"type": "button", "label": "Заменить батарею (100 %)"},
    "kettle": {"type": "check", "label": "Чайник включён (2000 Вт)"},
    "extra_load": {"type": "scale", "label": "Прочая нагрузка в сети", "lo": 0, "hi": 2500, "unit": "Вт"},
    "voltage_sag": {"type": "scale", "label": "Просадка напряжения", "lo": 0, "hi": 60, "unit": "В"},
    "pressure_shift": {"type": "scale", "label": "Атмосферный фронт", "lo": -40, "hi": 40, "unit": "гПа"},
}

MANUAL_RANGES = {
    "temperature": (-30, 50),
    "humidity": (0, 100),
    "co2": (400, 3000),
    "pressure": (950, 1060),
    "light": (0, 30000),
    "power": (0, 3500),
    "voltage": (150, 260),
    "soil_moisture": (0, 100),
    "battery": (0, 100),
    "leak": (0, 1),
    "door": (0, 1),
    "motion": (0, 1),
}

MIN_SPAN = {
    "temperature": 2.0,
    "humidity": 6.0,
    "co2": 150.0,
    "pressure": 3.0,
    "light": 600.0,
    "power": 60.0,
    "voltage": 4.0,
    "soil_moisture": 6.0,
    "battery": 4.0,
    "leak": 1.0,
    "door": 1.0,
    "motion": 1.0,
}

BINARY_TEXT = {
    "leak": ("сухо", "ПРОТЕЧКА!"),
    "door": ("закрыта", "ОТКРЫТА"),
    "motion": ("нет движения", "движение"),
}


def pick_font_family(root: tk.Tk) -> str:
    families = set(tkfont.families(root))
    for name in ("Segoe UI", "SF Pro Text", "Inter", "Noto Sans", "DejaVu Sans", "Helvetica"):
        if name in families:
            return name
    return "TkDefaultFont"


def format_value(metric: str, value: float) -> str:
    if metric in BINARY:
        return BINARY_TEXT[metric][1 if value >= 0.5 else 0]
    if metric in ("co2", "light", "power"):
        return f"{value:.0f}"
    return f"{value:.1f}"


def state_color(device: Device) -> str:
    if device.state == ONLINE:
        return OK
    if device.state in (CONNECTING, LOST):
        return WARN
    if device.state == ERROR or "оборв" in device.state_text:
        return BAD
    return GRAY


class Theme:
    def __init__(self, root: tk.Tk) -> None:
        self.family = pick_font_family(root)
        self.base = (self.family, 10)
        self.bold = (self.family, 10, "bold")
        self.small = (self.family, 9)
        self.title = (self.family, 16, "bold")
        self.big = (self.family, 26, "bold")
        self.mono = ("Consolas" if "Consolas" in tkfont.families(root) else "DejaVu Sans Mono", 9)
        root.configure(bg=BG)
        root.option_add("*Font", self.base)
        root.option_add("*TCombobox*Listbox.background", CARD)
        root.option_add("*TCombobox*Listbox.foreground", FG)
        root.option_add("*TCombobox*Listbox.selectBackground", ACCENT)
        root.option_add("*TCombobox*Listbox.font", self.base)
        style = ttk.Style(root)
        style.theme_use("clam")
        style.configure(".", background=BG, foreground=FG, fieldbackground=CARD, bordercolor=BORDER, lightcolor=BORDER, darkcolor=BORDER, troughcolor=CARD, focuscolor=BG, font=self.base)
        style.configure("TFrame", background=BG)
        style.configure("Panel.TFrame", background=PANEL)
        style.configure("Card.TFrame", background=CARD)
        style.configure("TLabel", background=BG, foreground=FG)
        style.configure("Panel.TLabel", background=PANEL)
        style.configure("Card.TLabel", background=CARD)
        style.configure("Muted.TLabel", foreground=MUTED)
        style.configure("PanelMuted.TLabel", background=PANEL, foreground=MUTED)
        style.configure("CardMuted.TLabel", background=CARD, foreground=MUTED, font=self.small)
        style.configure("Title.TLabel", font=self.title)
        style.configure("Section.TLabel", background=PANEL, foreground=MUTED, font=(self.family, 9, "bold"))
        style.configure("Big.TLabel", background=CARD, font=self.big)
        style.configure("TButton", background=CARD, foreground=FG, padding=(12, 6), borderwidth=1, relief="flat")
        style.map("TButton", background=[("active", "#2d3641"), ("disabled", PANEL)], foreground=[("disabled", GRAY)])
        style.configure("Accent.TButton", background=ACCENT, foreground="#08111f", font=self.bold)
        style.map("Accent.TButton", background=[("active", "#6aaeff"), ("disabled", PANEL)], foreground=[("disabled", GRAY)])
        style.configure("Danger.TButton", background="#4a2523", foreground="#ffb4ad")
        style.map("Danger.TButton", background=[("active", "#63302d"), ("disabled", PANEL)], foreground=[("disabled", GRAY)])
        style.configure("TCheckbutton", background=PANEL, foreground=FG, indicatorbackground=CARD, indicatorforeground=ACCENT)
        style.map("TCheckbutton", background=[("active", PANEL)], indicatorbackground=[("selected", ACCENT)])
        style.configure("Card.TCheckbutton", background=CARD)
        style.map("Card.TCheckbutton", background=[("active", CARD)], indicatorbackground=[("selected", ACCENT)])
        style.configure("Dialog.TCheckbutton", background=BG)
        style.map("Dialog.TCheckbutton", background=[("active", BG)], indicatorbackground=[("selected", ACCENT)])
        style.configure("TEntry", fieldbackground=CARD, foreground=FG, insertcolor=FG, padding=5)
        style.configure("TCombobox", fieldbackground=CARD, background=CARD, foreground=FG, arrowcolor=FG, padding=4)
        style.map("TCombobox", fieldbackground=[("readonly", CARD)], foreground=[("readonly", FG)])
        style.configure("Horizontal.TScale", background=ACCENT, troughcolor="#3a4553", bordercolor=PANEL, lightcolor=ACCENT, darkcolor=ACCENT, sliderlength=20, borderwidth=0)
        style.map("Horizontal.TScale", background=[("disabled", GRAY), ("active", "#6aaeff")], lightcolor=[("disabled", GRAY)], darkcolor=[("disabled", GRAY)])
        style.configure("Card.Horizontal.TScale", background=ACCENT, troughcolor="#3a4553", bordercolor=CARD, lightcolor=ACCENT, darkcolor=ACCENT, sliderlength=20, borderwidth=0)
        style.map("Card.Horizontal.TScale", background=[("disabled", GRAY), ("active", "#6aaeff")], lightcolor=[("disabled", GRAY)], darkcolor=[("disabled", GRAY)])
        style.configure("Treeview", background=PANEL, fieldbackground=PANEL, foreground=FG, rowheight=22, borderwidth=0, font=self.mono)
        style.map("Treeview", background=[("selected", "#2d3a4d")], foreground=[("selected", FG)])
        style.configure("Treeview.Heading", background=CARD, foreground=MUTED, relief="flat", font=self.bold, padding=5)
        style.map("Treeview.Heading", background=[("active", CARD)])
        style.configure("TPanedwindow", background=BG)
        style.configure("Vertical.TScrollbar", background=CARD, troughcolor=PANEL, arrowcolor=MUTED)


class DeviceDialog(tk.Toplevel):
    def __init__(self, parent: tk.Tk, theme: Theme, existing: DeviceConfig | None, template: DeviceConfig | None, taken: set[str]) -> None:
        super().__init__(parent)
        self.configure(bg=BG)
        self.title("Изменить устройство" if existing else "Добавить устройство")
        self.transient(parent)
        self.resizable(False, False)
        self.result: DeviceConfig | None = None
        self.existing = existing
        self.taken = taken
        src = existing or template or DeviceConfig(name="")
        self.kind_names = {title: key for key, (title, _) in TEMPLATES.items()}
        kind = existing.kind if existing else "room"
        default_name = existing.name if existing else self.suggest(kind)
        self.auto_name = None if existing else default_name

        self.v_name = tk.StringVar(value=default_name)
        self.v_kind = tk.StringVar(value=TEMPLATES[kind][0])
        self.v_host = tk.StringVar(value=src.host)
        self.v_port = tk.StringVar(value=str(src.port))
        self.v_tls = tk.BooleanVar(value=src.tls)
        self.v_insecure = tk.BooleanVar(value=src.insecure)
        self.v_user = tk.StringVar(value=existing.username if existing else "")
        self.v_pass = tk.StringVar(value=existing.password if existing else "")
        self.v_cid = tk.StringVar(value=existing.client_id if existing else "")
        self.v_interval = tk.StringVar(value=f"{(existing.interval if existing else 5):g}")
        self.v_qos = tk.StringVar(value=str(existing.qos if existing else 0))
        self.v_remember = tk.BooleanVar(value=existing.remember_password if existing else False)
        self.last_user = self.v_user.get()
        self.v_user.trace_add("write", self.on_user)

        body = ttk.Frame(self, padding=20)
        body.grid(sticky="nsew")
        body.columnconfigure(1, weight=1)
        row = 0

        def section(text: str) -> None:
            nonlocal row
            ttk.Label(body, text=text.upper(), style="Muted.TLabel", font=theme.bold).grid(row=row, column=0, columnspan=2, sticky="w", pady=(10 if row else 0, 6))
            row += 1

        def field(label: str, widget: tk.Widget) -> None:
            nonlocal row
            ttk.Label(body, text=label).grid(row=row, column=0, sticky="w", padx=(0, 14), pady=4)
            widget.grid(row=row, column=1, sticky="ew", pady=4)
            row += 1

        section("Устройство")
        name_entry = ttk.Entry(body, textvariable=self.v_name, width=34)
        if existing:
            name_entry.state(["disabled"])
        field("Имя (a-z, 0-9, _ -)", name_entry)
        kind_box = ttk.Combobox(body, textvariable=self.v_kind, values=[t for t, _ in TEMPLATES.values()], state="disabled" if existing else "readonly")
        kind_box.bind("<<ComboboxSelected>>", self.on_kind)
        field("Тип устройства", kind_box)
        self.metrics_label = ttk.Label(body, text="", style="Muted.TLabel", font=theme.small)
        self.metrics_label.grid(row=row, column=1, sticky="w")
        row += 1
        self.update_metrics()

        section("Брокер")
        field("Адрес", ttk.Entry(body, textvariable=self.v_host))
        field("Порт", ttk.Entry(body, textvariable=self.v_port))
        tls_row = ttk.Frame(body)
        ttk.Checkbutton(tls_row, text="TLS (порт 8883)", variable=self.v_tls, style="Dialog.TCheckbutton", command=self.on_tls).pack(side="left")
        ttk.Checkbutton(tls_row, text="не проверять сертификат", variable=self.v_insecure, style="Dialog.TCheckbutton").pack(side="left", padx=(16, 0))
        field("Шифрование", tls_row)

        section("Учётные данные (создаются в веб-панели)")
        field("Логин", ttk.Entry(body, textvariable=self.v_user))
        field("Пароль", ttk.Entry(body, textvariable=self.v_pass, show="•"))
        field("Client ID (пусто = имя)", ttk.Entry(body, textvariable=self.v_cid))
        ttk.Checkbutton(body, text="запомнить пароль в файле", variable=self.v_remember, style="Dialog.TCheckbutton").grid(row=row, column=1, sticky="w")
        row += 1

        section("Отправка")
        field("Интервал, сек", ttk.Entry(body, textvariable=self.v_interval))
        field("QoS показаний", ttk.Combobox(body, textvariable=self.v_qos, values=["0", "1"], state="readonly", width=4))

        self.error = ttk.Label(body, text="", foreground=BAD)
        self.error.grid(row=row, column=0, columnspan=2, sticky="w", pady=(10, 0))
        row += 1
        buttons = ttk.Frame(body)
        buttons.grid(row=row, column=0, columnspan=2, sticky="e", pady=(12, 0))
        ttk.Button(buttons, text="Отмена", command=self.destroy).pack(side="right", padx=(8, 0))
        ttk.Button(buttons, text="Сохранить" if existing else "Добавить", style="Accent.TButton", command=self.submit).pack(side="right")
        self.bind("<Return>", lambda e: self.submit())
        self.bind("<Escape>", lambda e: self.destroy())
        self.grab_set()
        self.update_idletasks()
        x = parent.winfo_rootx() + (parent.winfo_width() - self.winfo_width()) // 2
        y = parent.winfo_rooty() + max(0, (parent.winfo_height() - self.winfo_height()) // 3)
        self.geometry(f"+{max(0, x)}+{max(0, y)}")

    def suggest(self, kind: str) -> str:
        base = kind
        n = 1
        while f"{base}{n}" in self.taken:
            n += 1
        return f"{base}{n}"

    def selected_kind(self) -> str:
        return self.kind_names[self.v_kind.get()]

    def update_metrics(self) -> None:
        metrics = TEMPLATES[self.selected_kind()][1]
        self.metrics_label.configure(text="метрики: " + ", ".join(metrics))

    def on_kind(self, event=None) -> None:
        self.update_metrics()
        if self.auto_name is not None and self.v_name.get() == self.auto_name:
            self.auto_name = self.suggest(self.selected_kind())
            self.v_name.set(self.auto_name)

    def on_user(self, *args) -> None:
        user = self.v_user.get().strip()
        name = self.v_name.get().strip()
        follow = name in ("", self.auto_name, self.last_user)
        if follow and user and user != "sensors" and validate_name(user):
            self.v_name.set(user)
            self.auto_name = None
        self.last_user = user

    def on_tls(self) -> None:
        port = self.v_port.get().strip()
        if self.v_tls.get() and port == "1883":
            self.v_port.set("8883")
        elif not self.v_tls.get() and port == "8883":
            self.v_port.set("1883")

    def submit(self) -> None:
        name = self.v_name.get().strip()
        if not validate_name(name):
            self.error.configure(text="Имя: только латиница a-z, цифры, _ и -")
            return
        if not self.existing and name in self.taken:
            self.error.configure(text="Устройство с таким именем уже есть")
            return
        try:
            port = int(self.v_port.get())
            interval = float(self.v_interval.get().replace(",", "."))
            if not 0 < port < 65536 or interval < 0.5:
                raise ValueError
        except ValueError:
            self.error.configure(text="Порт 1-65535, интервал не меньше 0.5 сек")
            return
        user = self.v_user.get().strip()
        if user and user != "sensors" and user != name:
            fix = messagebox.askyesnocancel(
                "Имя не совпадает с логином",
                f"Учётная запись «{user}» может публиковать только в топики sensors/{user}/…, "
                f"а устройство «{name}» будет писать в sensors/{name}/…, и брокер его не пустит.\n\n"
                f"Переименовать устройство в «{user}»?",
                parent=self,
            )
            if fix is None:
                return
            if fix:
                if not validate_name(user) or (not self.existing and user in self.taken):
                    self.error.configure(text="Нельзя переименовать: такое имя недопустимо или уже занято")
                    return
                name = user
                self.v_name.set(user)
        host = self.v_host.get().strip()
        if not host:
            self.error.configure(text="Укажите адрес брокера")
            return
        self.result = DeviceConfig(
            name=name,
            kind=self.selected_kind(),
            host=host,
            port=port,
            tls=self.v_tls.get(),
            insecure=self.v_insecure.get(),
            ca_file=self.existing.ca_file if self.existing else "",
            username=self.v_user.get().strip(),
            password=self.v_pass.get(),
            client_id=self.v_cid.get().strip(),
            interval=interval,
            qos=int(self.v_qos.get()),
            remember_password=self.v_remember.get(),
        )
        self.destroy()


class DeviceRow(tk.Frame):
    def __init__(self, parent, device: Device, theme: Theme, on_select) -> None:
        super().__init__(parent, bg=PANEL, padx=12, pady=9, cursor="hand2")
        self.device = device
        self.dot = tk.Canvas(self, width=14, height=14, bg=PANEL, highlightthickness=0)
        self.dot.grid(row=0, column=0, rowspan=2, padx=(0, 10))
        self.oval = self.dot.create_oval(2, 2, 12, 12, fill=GRAY, outline="")
        self.title = tk.Label(self, text=device.name, bg=PANEL, fg=FG, font=theme.bold, anchor="w")
        self.title.grid(row=0, column=1, sticky="w")
        self.sub = tk.Label(self, text="", bg=PANEL, fg=MUTED, font=theme.small, anchor="w", justify="left", wraplength=190)
        self.sub.grid(row=1, column=1, sticky="w")
        self.columnconfigure(1, weight=1)
        for widget in (self, self.dot, self.title, self.sub):
            widget.bind("<Button-1>", lambda e: on_select(device.name))
        self.selected = False

    def refresh(self, selected: bool) -> None:
        color = state_color(self.device)
        self.dot.itemconfigure(self.oval, fill=color)
        kind = TEMPLATES[self.device.cfg.kind][0]
        self.sub.configure(text=f"{kind} · {self.device.state_text}")
        bg = "#26303d" if selected else PANEL
        for widget in (self, self.dot, self.title, self.sub):
            widget.configure(bg=bg)


class MetricCard(ttk.Frame):
    def __init__(self, parent, device: Device, metric: str, theme: Theme) -> None:
        super().__init__(parent, style="Card.TFrame", padding=14)
        self.device = device
        self.metric = metric
        self.columnconfigure(0, weight=1)
        header = ttk.Frame(self, style="Card.TFrame")
        header.grid(row=0, column=0, sticky="ew")
        ttk.Label(header, text=METRIC_TITLES[metric], style="Card.TLabel", font=theme.bold).pack(anchor="w")
        ttk.Label(header, text=f"sensors/{device.name}/{metric}", style="CardMuted.TLabel").pack(anchor="w")
        value_row = ttk.Frame(self, style="Card.TFrame")
        value_row.grid(row=1, column=0, sticky="w", pady=(4, 0))
        self.value = ttk.Label(value_row, text="—", style="Big.TLabel")
        self.value.pack(side="left")
        self.unit = ttk.Label(value_row, text=UNITS[metric], style="Card.TLabel", foreground=MUTED, font=(theme.family, 12))
        self.unit.pack(side="left", padx=(6, 0), pady=(10, 0))
        self.canvas = tk.Canvas(self, height=70, bg=CARD, highlightthickness=0)
        self.canvas.grid(row=2, column=0, sticky="nsew", pady=(6, 6))
        self.rowconfigure(2, weight=1)
        manual = ttk.Frame(self, style="Card.TFrame")
        manual.grid(row=3, column=0, sticky="ew")
        manual.columnconfigure(1, weight=1)
        lo, hi = MANUAL_RANGES[metric]
        self.manual_var = tk.BooleanVar(value=metric in device.model.manual)
        self.scale_var = tk.DoubleVar(value=device.model.manual.get(metric, device.current.get(metric, lo)))
        ttk.Checkbutton(manual, text="Ручное значение", variable=self.manual_var, style="Card.TCheckbutton", command=self.on_toggle).grid(row=0, column=0, sticky="w")
        self.scale = ttk.Scale(manual, from_=lo, to=hi, variable=self.scale_var, style="Card.Horizontal.TScale", command=self.on_scale)
        self.scale.grid(row=0, column=1, sticky="ew", padx=(12, 8))
        self.manual_label = ttk.Label(manual, text="", style="CardMuted.TLabel", width=8, anchor="e")
        self.manual_label.grid(row=0, column=2)
        self.sync_manual_state()

    def sync_manual_state(self) -> None:
        enabled = self.manual_var.get()
        if enabled:
            self.scale.state(["!disabled"])
            self.manual_label.configure(text=self.format_manual(self.scale_var.get()))
        else:
            self.scale.state(["disabled"])
            self.manual_label.configure(text="авто")

    def format_manual(self, value: float) -> str:
        if self.metric in BINARY:
            return "1" if value >= 0.5 else "0"
        return f"{value:.1f}" if self.metric not in ("co2", "light", "power") else f"{value:.0f}"

    def on_toggle(self) -> None:
        if self.manual_var.get():
            self.scale_var.set(self.device.current.get(self.metric, 0))
            self.device.set_manual(self.metric, self.scale_var.get())
        else:
            self.device.set_manual(self.metric, None)
        self.sync_manual_state()

    def on_scale(self, raw: str) -> None:
        value = float(raw)
        if self.metric in BINARY:
            value = 1.0 if value >= 0.5 else 0.0
        self.device.set_manual(self.metric, value)
        self.manual_label.configure(text=self.format_manual(value))

    def refresh(self) -> None:
        value = self.device.current.get(self.metric)
        if value is None:
            return
        self.value.configure(text=format_value(self.metric, value))
        self.unit.configure(text="" if self.metric in BINARY else UNITS[self.metric])
        alarm = (self.metric == "leak" and value >= 0.5) or (self.metric == "door" and value >= 0.5) or (self.metric == "battery" and value < 20)
        self.value.configure(foreground=BAD if alarm else FG)
        if self.metric in self.device.model.manual:
            self.value.configure(foreground=WARN)
        self.draw()

    def draw(self) -> None:
        canvas = self.canvas
        canvas.delete("all")
        width = max(canvas.winfo_width(), 50)
        height = max(canvas.winfo_height(), 30)
        data = list(self.device.history[self.metric])
        if len(data) < 2:
            return
        lo, hi = min(data), max(data)
        span = MIN_SPAN.get(self.metric, 1.0)
        if hi - lo < span:
            mid = (hi + lo) / 2
            lo, hi = mid - span / 2, mid + span / 2
        pad = (hi - lo) * 0.12
        lo, hi = lo - pad, hi + pad
        left, right, top, bottom = 4, width - 4, 6, height - 6
        for frac in (0.0, 0.5, 1.0):
            y = top + (bottom - top) * frac
            canvas.create_line(left, y, right, y, fill=BORDER)
        step = (right - left) / max(len(data) - 1, 1)
        points = []
        for i, v in enumerate(data):
            points.append(left + i * step)
            points.append(bottom - (v - lo) / (hi - lo) * (bottom - top))
        canvas.create_line(*points, fill=ACCENT, width=2, smooth=self.metric not in BINARY)
        canvas.create_oval(points[-2] - 3, points[-1] - 3, points[-2] + 3, points[-1] + 3, fill=ACCENT, outline="")


class App:
    def __init__(self, root: tk.Tk) -> None:
        self.root = root
        root.title("Симулятор IoT-датчиков — mqttmon")
        root.geometry("1240x800")
        root.minsize(1000, 640)
        self.theme = Theme(root)
        self.events: queue.Queue[Event] = queue.Queue()
        self.log: deque[Event] = deque(maxlen=3000)
        self.engine = Engine()
        self.rows: dict[str, DeviceRow] = {}
        self.selected: str | None = None
        self.cards: dict[str, MetricCard] = {}
        self.ctrl_vars: dict[str, tk.Variable] = {}
        self.ctrl_widgets: dict[str, tk.Widget] = {}
        self.ctrl_value_labels: dict[str, ttk.Label] = {}
        self.suppress = False
        self.shown_version = -1
        self.shown_device: str | None = None
        self.last_defaults: DeviceConfig | None = None
        self.filter_var = tk.BooleanVar(value=False)
        self.build_layout()
        for cfg, conditions in load_devices():
            device = self.create_device(cfg)
            apply_conditions(device, conditions)
            self.last_defaults = cfg
        names = list(self.rows)
        if names:
            self.select(names[0])
        else:
            self.show_empty()
        self.engine.start()
        root.protocol("WM_DELETE_WINDOW", self.on_close)
        root.after(250, self.poll)

    def build_layout(self) -> None:
        theme = self.theme
        outer = ttk.PanedWindow(self.root, orient="vertical")
        outer.pack(fill="both", expand=True)
        top = ttk.Frame(outer)
        outer.add(top, weight=4)

        side = ttk.Frame(top, style="Panel.TFrame", width=270)
        side.pack(side="left", fill="y")
        side.pack_propagate(False)
        ttk.Label(side, text="УСТРОЙСТВА", style="Section.TLabel").pack(anchor="w", padx=14, pady=(14, 8))
        self.list_frame = ttk.Frame(side, style="Panel.TFrame")
        self.list_frame.pack(fill="both", expand=True)
        buttons = ttk.Frame(side, style="Panel.TFrame", padding=12)
        buttons.pack(fill="x", side="bottom")
        ttk.Button(buttons, text="＋  Добавить устройство", style="Accent.TButton", command=self.add_device).pack(fill="x")
        small = ttk.Frame(buttons, style="Panel.TFrame")
        small.pack(fill="x", pady=(8, 0))
        small.columnconfigure((0, 1), weight=1)
        ttk.Button(small, text="Изменить", command=self.edit_device).grid(row=0, column=0, sticky="ew", padx=(0, 4))
        ttk.Button(small, text="Удалить", command=self.delete_device).grid(row=0, column=1, sticky="ew", padx=(4, 0))

        self.main = ttk.Frame(top, padding=(18, 14, 18, 8))
        self.main.pack(side="left", fill="both", expand=True)

        bottom = ttk.Frame(outer, style="Panel.TFrame")
        outer.add(bottom, weight=2)
        head = ttk.Frame(bottom, style="Panel.TFrame", padding=(14, 8, 14, 4))
        head.pack(fill="x")
        ttk.Label(head, text="ЖУРНАЛ MQTT", style="Section.TLabel").pack(side="left")
        ttk.Checkbutton(head, text="только выбранное устройство", variable=self.filter_var, command=self.rebuild_log).pack(side="left", padx=20)
        ttk.Button(head, text="Очистить", command=self.clear_log).pack(side="right")
        table = ttk.Frame(bottom, style="Panel.TFrame")
        table.pack(fill="both", expand=True, padx=14, pady=(0, 12))
        columns = ("time", "device", "dir", "topic", "payload")
        self.tree = ttk.Treeview(table, columns=columns, show="headings", selectmode="browse")
        for col, title, width, stretch in (
            ("time", "Время", 95, False),
            ("device", "Устройство", 110, False),
            ("dir", "Направление", 120, False),
            ("topic", "Топик", 270, False),
            ("payload", "Данные (payload)", 600, True),
        ):
            self.tree.heading(col, text=title, anchor="w")
            self.tree.column(col, width=width, stretch=stretch, anchor="w")
        scroll = ttk.Scrollbar(table, orient="vertical", command=self.tree.yview)
        self.tree.configure(yscrollcommand=scroll.set)
        self.tree.pack(side="left", fill="both", expand=True)
        scroll.pack(side="right", fill="y")
        for direction, color in DIRECTION_COLORS.items():
            self.tree.tag_configure(direction, foreground=color)
        self.tree.tag_configure("error", foreground=BAD)

    def clear_main(self) -> None:
        for child in self.main.winfo_children():
            child.destroy()
        self.cards = {}
        self.ctrl_vars = {}
        self.ctrl_widgets = {}
        self.ctrl_value_labels = {}

    def show_empty(self) -> None:
        self.clear_main()
        self.shown_device = None
        box = ttk.Frame(self.main)
        box.place(relx=0.5, rely=0.4, anchor="center")
        ttk.Label(box, text="Нет устройств", style="Title.TLabel").pack()
        ttk.Label(box, text="Нажмите «Добавить устройство», задайте логин и пароль,\nсозданные в веб-панели брокера, и подключите его.", style="Muted.TLabel", justify="center").pack(pady=10)

    def create_device(self, cfg: DeviceConfig) -> Device:
        device = Device(cfg, self.events.put)
        self.engine.add(device)
        row = DeviceRow(self.list_frame, device, self.theme, self.select)
        row.pack(fill="x")
        self.rows[cfg.name] = row
        row.refresh(False)
        return device

    def current(self) -> Device | None:
        return self.engine.devices.get(self.selected) if self.selected else None

    def add_device(self) -> None:
        dialog = DeviceDialog(self.root, self.theme, None, self.last_defaults, set(self.engine.devices))
        self.root.wait_window(dialog)
        if dialog.result:
            self.last_defaults = dialog.result
            self.create_device(dialog.result)
            self.select(dialog.result.name)

    def edit_device(self) -> None:
        device = self.current()
        if not device:
            return
        if device.is_active():
            messagebox.showinfo("Изменить устройство", "Сначала отключите устройство.", parent=self.root)
            return
        dialog = DeviceDialog(self.root, self.theme, device.cfg, None, set(self.engine.devices))
        self.root.wait_window(dialog)
        if dialog.result:
            device.cfg = dialog.result
            self.last_defaults = dialog.result
            self.shown_device = None
            self.select(device.name)

    def delete_device(self) -> None:
        device = self.current()
        if not device:
            return
        if not messagebox.askyesno("Удалить устройство", f"Удалить устройство «{device.name}»?", parent=self.root):
            return
        self.engine.remove(device.name)
        threading.Thread(target=device.disconnect, daemon=True).start()
        self.rows.pop(device.name).destroy()
        self.selected = None
        self.shown_device = None
        names = list(self.rows)
        if names:
            self.select(names[0])
        else:
            self.show_empty()

    def select(self, name: str) -> None:
        self.selected = name
        if self.shown_device != name:
            self.build_device_view()
        if self.filter_var.get():
            self.rebuild_log()

    def build_device_view(self) -> None:
        device = self.current()
        if not device:
            return
        self.clear_main()
        self.shown_device = device.name
        theme = self.theme
        self.main.columnconfigure(0, weight=1)
        self.main.rowconfigure(2, weight=1)

        head = ttk.Frame(self.main)
        head.grid(row=0, column=0, sticky="ew")
        head.columnconfigure(1, weight=1)
        self.head_dot = tk.Canvas(head, width=18, height=18, bg=BG, highlightthickness=0)
        self.head_dot.grid(row=0, column=0, padx=(0, 10))
        self.head_oval = self.head_dot.create_oval(2, 2, 16, 16, fill=GRAY, outline="")
        self.head_title = ttk.Label(head, text=device.name, style="Title.TLabel")
        self.head_title.grid(row=0, column=1, sticky="w")
        self.head_status = ttk.Label(head, text="", font=theme.bold)
        self.head_status.grid(row=0, column=2, sticky="e")
        self.head_info = ttk.Label(head, text="", style="Muted.TLabel")
        self.head_info.grid(row=1, column=0, columnspan=3, sticky="w", pady=(2, 0))

        actions = ttk.Frame(self.main)
        actions.grid(row=1, column=0, sticky="ew", pady=(12, 12))
        self.btn_connect = ttk.Button(actions, text="Подключить", style="Accent.TButton", command=self.do_connect)
        self.btn_disconnect = ttk.Button(actions, text="Отключить", command=self.do_disconnect)
        self.btn_drop = ttk.Button(actions, text="Оборвать связь (имитация сбоя)", style="Danger.TButton", command=self.do_drop)
        self.btn_send = ttk.Button(actions, text="Отправить сейчас", command=self.do_send)
        for button in (self.btn_connect, self.btn_disconnect, self.btn_drop, self.btn_send):
            button.pack(side="left", padx=(0, 8))

        body = ttk.Frame(self.main)
        body.grid(row=2, column=0, sticky="nsew")
        body.columnconfigure(0, weight=1)
        body.columnconfigure(1, weight=0, minsize=330)
        body.rowconfigure(0, weight=1)

        grid = ttk.Frame(body)
        grid.grid(row=0, column=0, sticky="nsew", padx=(0, 14))
        count = len(device.metrics)
        cols = 1 if count == 1 else 2
        for c in range(cols):
            grid.columnconfigure(c, weight=1, uniform="cards")
        for r in range((count + cols - 1) // cols):
            grid.rowconfigure(r, weight=1, uniform="cardrows")
        for index, metric in enumerate(device.metrics):
            card = MetricCard(grid, device, metric, theme)
            card.grid(row=index // cols, column=index % cols, sticky="nsew", padx=5, pady=5)
            self.cards[metric] = card

        panel = ttk.Frame(body, style="Panel.TFrame", padding=16)
        panel.grid(row=0, column=1, sticky="nsew")
        panel.columnconfigure(0, weight=1)
        ttk.Label(panel, text="УСЛОВИЯ", style="Section.TLabel").grid(row=0, column=0, sticky="w")
        ttk.Label(panel, text="Показания плавно идут к новому равновесию", style="PanelMuted.TLabel", font=theme.small).grid(row=1, column=0, sticky="w", pady=(0, 10))
        row = 2
        for key in TEMPLATE_CONTROLS[device.cfg.kind]:
            self.build_control(panel, row, key, device)
            row += 1
        self.shown_version = -1
        self.refresh_controls(device)

    def build_control(self, panel: ttk.Frame, row: int, key: str, device: Device) -> None:
        spec = CONTROLS[key]
        kind = spec["type"]
        if kind == "scale":
            frame = ttk.Frame(panel, style="Panel.TFrame")
            frame.grid(row=row, column=0, sticky="ew", pady=4)
            frame.columnconfigure(0, weight=1)
            ttk.Label(frame, text=spec["label"], style="Panel.TLabel").grid(row=0, column=0, sticky="w")
            value_label = ttk.Label(frame, text="", style="Panel.TLabel", font=self.theme.bold)
            value_label.grid(row=0, column=1, sticky="e")
            var = tk.DoubleVar(value=getattr(device.model.conditions, key))
            scale = ttk.Scale(frame, from_=spec["lo"], to=spec["hi"], variable=var, command=lambda raw, k=key: self.on_scale(k, raw))
            scale.grid(row=1, column=0, columnspan=2, sticky="ew", pady=(4, 0))
            self.ctrl_vars[key] = var
            self.ctrl_value_labels[key] = value_label
        elif kind == "check":
            var = tk.BooleanVar(value=getattr(device.model.conditions, key))
            widget = ttk.Checkbutton(panel, text=spec["label"], variable=var, command=lambda k=key: self.on_check(k))
            widget.grid(row=row, column=0, sticky="w", pady=4)
            self.ctrl_vars[key] = var
        elif kind == "toggle":
            var = tk.BooleanVar(value=getattr(device.model.conditions, key))
            button = ttk.Button(panel, text="", command=lambda k=key: self.on_toggle(k))
            button.grid(row=row, column=0, sticky="ew", pady=4)
            self.ctrl_vars[key] = var
            self.ctrl_widgets[key] = button
        else:
            button = ttk.Button(panel, text=spec["label"], command=self.on_replace_battery)
            button.grid(row=row, column=0, sticky="ew", pady=4)

    def format_control(self, key: str, value: float) -> str:
        unit = CONTROLS[key]["unit"]
        text = f"{value:+.0f}" if key == "pressure_shift" else f"{value:.0f}"
        return f"{text} {unit}".strip()

    def refresh_controls(self, device: Device) -> None:
        self.suppress = True
        try:
            conditions = device.model.conditions
            for key, var in self.ctrl_vars.items():
                spec = CONTROLS[key]
                value = getattr(conditions, key)
                if spec["type"] == "toggle":
                    var.set(bool(value))
                    self.ctrl_widgets[key].configure(text=spec["on"] if value else spec["off"])
                elif spec["type"] == "scale":
                    var.set(float(value))
                    self.ctrl_value_labels[key].configure(text=self.format_control(key, float(value)))
                else:
                    var.set(bool(value))
        finally:
            self.suppress = False
        self.shown_version = device.controls_version

    def on_scale(self, key: str, raw: str) -> None:
        device = self.current()
        if not device or self.suppress:
            return
        value = float(raw)
        if key == "people":
            value = int(round(value))
        elif key in ("outdoor_temp", "extra_load", "voltage_sag", "pressure_shift", "daylight", "battery_drain"):
            value = round(value)
        current = getattr(device.model.conditions, key)
        value = type(current)(value)
        device.set_condition(key, value)
        self.ctrl_value_labels[key].configure(text=self.format_control(key, float(value)))

    def on_check(self, key: str) -> None:
        device = self.current()
        if device and not self.suppress:
            device.set_condition(key, bool(self.ctrl_vars[key].get()))

    def on_toggle(self, key: str) -> None:
        device = self.current()
        if not device:
            return
        new = not getattr(device.model.conditions, key)
        device.set_condition(key, new)
        self.refresh_controls(device)

    def on_replace_battery(self) -> None:
        device = self.current()
        if device:
            device.replace_battery()

    def do_connect(self) -> None:
        device = self.current()
        if not device or device.is_active():
            return
        if device.cfg.username and not device.cfg.password:
            password = simpledialog.askstring("Пароль", f"Пароль пользователя «{device.cfg.username}»:", show="•", parent=self.root)
            if password is None:
                return
            device.cfg.password = password
        device.connect()

    def do_disconnect(self) -> None:
        device = self.current()
        if device:
            threading.Thread(target=device.disconnect, daemon=True).start()

    def do_drop(self) -> None:
        device = self.current()
        if device:
            threading.Thread(target=device.drop_connection, daemon=True).start()

    def do_send(self) -> None:
        device = self.current()
        if device and device.state == ONLINE:
            threading.Thread(target=device.send_now, daemon=True).start()

    def add_log_row(self, event: Event, scroll: bool) -> None:
        stamp = datetime.fromtimestamp(event.ts).strftime("%H:%M:%S.%f")[:-3]
        tags = (event.direction,)
        if event.level == "error":
            tags = ("error",)
        iid = self.tree.insert("", "end", values=(stamp, event.device, event.direction, event.topic, event.payload), tags=tags)
        if scroll:
            self.tree.see(iid)

    def clear_log(self) -> None:
        self.log.clear()
        self.tree.delete(*self.tree.get_children())

    def rebuild_log(self) -> None:
        self.tree.delete(*self.tree.get_children())
        for event in self.log:
            if self.visible(event):
                self.add_log_row(event, False)
        children = self.tree.get_children()
        if children:
            self.tree.see(children[-1])

    def visible(self, event: Event) -> bool:
        return not self.filter_var.get() or event.device == self.selected

    def drain_events(self) -> None:
        pending = []
        try:
            while len(pending) < 400:
                pending.append(self.events.get_nowait())
        except queue.Empty:
            pass
        if not pending:
            return
        at_bottom = self.tree.yview()[1] >= 0.98
        for event in pending:
            self.log.append(event)
            if self.visible(event):
                self.add_log_row(event, False)
        children = self.tree.get_children()
        excess = len(children) - 1500
        if excess > 0:
            self.tree.delete(*children[:excess])
        if at_bottom:
            children = self.tree.get_children()
            if children:
                self.tree.see(children[-1])

    def poll(self) -> None:
        try:
            self.drain_events()
            for name, row in self.rows.items():
                row.refresh(name == self.selected)
            device = self.current()
            if device and self.shown_device == device.name:
                self.refresh_device_view(device)
        finally:
            self.root.after(250, self.poll)

    def refresh_device_view(self, device: Device) -> None:
        cfg = device.cfg
        self.head_dot.itemconfigure(self.head_oval, fill=state_color(device))
        self.head_status.configure(text=device.state_text, foreground=state_color(device))
        scheme = "mqtts" if cfg.tls else "mqtt"
        self.head_info.configure(text=f"{scheme}://{cfg.host}:{cfg.port}   ·   логин: {cfg.username or '—'}   ·   Client ID: {cfg.effective_client_id()}   ·   интервал: {cfg.interval:g} с   ·   отправлено пакетов: {device.published}")
        active = device.is_active()
        online = device.state == ONLINE
        self.btn_connect.state(["disabled"] if active else ["!disabled"])
        self.btn_disconnect.state(["!disabled"] if active else ["disabled"])
        self.btn_drop.state(["!disabled"] if active else ["disabled"])
        self.btn_send.state(["!disabled"] if online else ["disabled"])
        for card in self.cards.values():
            card.refresh()
        if device.controls_version != self.shown_version:
            self.refresh_controls(device)

    def on_close(self) -> None:
        try:
            save_devices(self.engine.snapshot())
        except OSError:
            pass
        workers = [threading.Thread(target=d.disconnect, daemon=True) for d in self.engine.snapshot()]
        for worker in workers:
            worker.start()
        for worker in workers:
            worker.join(4.0)
        self.engine.stop()
        self.root.destroy()


def redirect_output() -> None:
    path = os.environ.get("MQTTMON_SIM_LOG")
    if not path:
        return
    try:
        log = open(path, "a", encoding="utf-8", buffering=1)
    except OSError:
        return
    sys.stdout = log
    sys.stderr = log


def main() -> int:
    redirect_output()
    if sys.platform == "win32":
        try:
            import ctypes
            ctypes.windll.shcore.SetProcessDpiAwareness(1)
        except Exception:
            pass
    root = tk.Tk()
    App(root)
    root.mainloop()
    return 0


if __name__ == "__main__":
    sys.exit(main())
