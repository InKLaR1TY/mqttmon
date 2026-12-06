from __future__ import annotations

import json
import os
import re
import socket
import ssl
import threading
import time
from collections import deque
from dataclasses import dataclass, field
from typing import Callable

import paho.mqtt.client as mqtt

from model import TEMPLATES, UNITS, Conditions, SensorModel

NAME_RE = re.compile(r"^[a-z0-9_-]{1,40}$")

TICK = 0.5
HISTORY_LEN = 120

IDLE = "idle"
CONNECTING = "connecting"
ONLINE = "online"
LOST = "lost"
ERROR = "error"

STATE_TEXT = {
    IDLE: "не подключено",
    CONNECTING: "подключение…",
    ONLINE: "в сети",
    LOST: "нет связи, переподключение…",
}

CONNACK_TEXT = {
    0: "соединение принято",
    1: "неподдерживаемая версия протокола",
    2: "неверный Client ID",
    3: "брокер недоступен",
    4: "неверный логин или пароль",
    5: "нет прав: имя устройства должно совпадать с логином из мастера (топики sensors/<логин>/…); либо вход временно заблокирован после 10 неудачных попыток",
}

CONNACK_V5 = {128: 3, 129: 3, 130: 1, 131: 3, 132: 1, 133: 2, 134: 4, 135: 5, 136: 3, 137: 3}


def validate_name(name: str) -> bool:
    return bool(NAME_RE.match(name))


def api_version_kwargs() -> dict:
    version = getattr(mqtt, "CallbackAPIVersion", None)
    return {"callback_api_version": version.VERSION2} if version is not None else {}


def connack_code(rc) -> int:
    value = getattr(rc, "value", rc)
    value = int(value)
    return CONNACK_V5.get(value, value)


def describe_exception(exc: BaseException, host: str, port: int) -> str:
    if isinstance(exc, ssl.SSLError):
        return f"ошибка TLS: {getattr(exc, 'reason', None) or exc}"
    if isinstance(exc, socket.gaierror):
        return f"адрес {host} не найден"
    if isinstance(exc, (socket.timeout, TimeoutError)):
        return f"брокер {host}:{port} не отвечает"
    if isinstance(exc, ConnectionRefusedError):
        return f"брокер {host}:{port} недоступен"
    if isinstance(exc, OSError):
        return f"нет связи с {host}:{port} ({exc.strerror or exc})"
    return str(exc)


@dataclass
class DeviceConfig:
    name: str
    kind: str = "room"
    host: str = os.environ.get("MQTTMON_SIM_HOST") or "localhost"
    port: int = int(os.environ.get("MQTTMON_SIM_PORT") or 1883)
    tls: bool = False
    insecure: bool = False
    ca_file: str = ""
    username: str = ""
    password: str = ""
    client_id: str = ""
    interval: float = 5.0
    qos: int = 0
    remember_password: bool = False

    def effective_client_id(self) -> str:
        return self.client_id or self.name

    def to_dict(self, with_password: bool) -> dict:
        data = dict(self.__dict__)
        if not (with_password and self.remember_password):
            data["password"] = ""
        return data

    @classmethod
    def from_dict(cls, data: dict) -> "DeviceConfig":
        known = {k: data[k] for k in cls.__dataclass_fields__ if k in data}
        return cls(**known)


@dataclass
class Event:
    ts: float
    device: str
    direction: str
    topic: str = ""
    payload: str = ""
    level: str = "info"


EventSink = Callable[[Event], None]


class Device:
    def __init__(self, cfg: DeviceConfig, sink: EventSink) -> None:
        self.cfg = cfg
        self.sink = sink
        metrics = list(TEMPLATES[cfg.kind][1])
        self.metrics = metrics
        self.model = SensorModel(cfg.kind, metrics)
        self.lock = threading.RLock()
        self.state = IDLE
        self.state_text = STATE_TEXT[IDLE]
        self.state_note = ""
        self.current: dict[str, float | int] = self.model.readings()
        self.history: dict[str, deque] = {m: deque(maxlen=HISTORY_LEN) for m in metrics}
        self.controls_version = 0
        self.last_publish = 0.0
        self.published = 0
        self.last_command = ""
        self._client: mqtt.Client | None = None
        self._generation = 0
        self._state_cv = threading.Condition()

    @property
    def name(self) -> str:
        return self.cfg.name

    @property
    def status_topic(self) -> str:
        return f"sensors/{self.name}/status"

    def topic(self, metric: str) -> str:
        return f"sensors/{self.name}/{metric}"

    def emit(self, direction: str, topic: str = "", payload: str = "", level: str = "info") -> None:
        self.sink(Event(time.time(), self.name, direction, topic, payload, level))

    def set_state(self, state: str, text: str | None = None) -> None:
        with self._state_cv:
            self.state = state
            self.state_text = text if text is not None else STATE_TEXT.get(state, state)
            self._state_cv.notify_all()

    def wait_state(self, states: set[str], timeout: float) -> bool:
        deadline = time.time() + timeout
        with self._state_cv:
            while self.state not in states:
                left = deadline - time.time()
                if left <= 0:
                    return False
                self._state_cv.wait(left)
            return True

    def is_active(self) -> bool:
        return self.state in (CONNECTING, ONLINE, LOST)

    def connect(self) -> None:
        if self.is_active():
            return
        self._generation += 1
        generation = self._generation
        self.set_state(CONNECTING)
        threading.Thread(target=self._connect_worker, args=(generation,), daemon=True).start()

    def _build_client(self) -> mqtt.Client:
        cfg = self.cfg
        client = mqtt.Client(
            client_id=cfg.effective_client_id(),
            protocol=mqtt.MQTTv311,
            **api_version_kwargs(),
        )
        if cfg.username:
            client.username_pw_set(cfg.username, cfg.password)
        if cfg.tls:
            ctx = ssl.create_default_context(cafile=cfg.ca_file or None)
            if cfg.insecure:
                ctx.check_hostname = False
                ctx.verify_mode = ssl.CERT_NONE
            client.tls_set_context(ctx)
        client.will_set(self.status_topic, "offline", qos=1, retain=True)
        client.reconnect_delay_set(min_delay=1, max_delay=4)
        client.on_connect = self._on_connect
        client.on_disconnect = self._on_disconnect
        client.on_message = self._on_message
        client.on_subscribe = self._on_subscribe
        client.on_connect_fail = self._on_connect_fail
        return client

    def _connect_worker(self, generation: int) -> None:
        cfg = self.cfg
        client = self._build_client()
        self._client = client
        scheme = "mqtts" if cfg.tls else "mqtt"
        user = cfg.username or "(аноним)"
        self.emit(
            "→ CONNECT",
            f"{scheme}://{cfg.host}:{cfg.port}",
            f"client_id={cfg.effective_client_id()} user={user} keepalive=30 will={self.status_topic}=offline",
        )
        try:
            client.connect(cfg.host, cfg.port, keepalive=30)
        except Exception as exc:
            if generation != self._generation:
                return
            self._fail(describe_exception(exc, cfg.host, cfg.port))
            self._client = None
            return
        if generation != self._generation:
            return
        client.loop_start()

    def _fail(self, text: str) -> None:
        self.set_state(ERROR, f"ошибка: {text}")
        self.emit("ОШИБКА", "", text, "error")

    def _is_current(self, client) -> bool:
        return client is self._client

    def _on_connect(self, client, userdata, flags, rc, *extra) -> None:
        if not self._is_current(client):
            return
        code = connack_code(rc)
        text = CONNACK_TEXT.get(code, f"код {code}")
        self.emit("← CONNACK", "", f"код {code}: {text}", "info" if code == 0 else "error")
        if code != 0:
            self._generation += 1
            self.set_state(ERROR, f"ошибка: {text}")
            threading.Thread(target=self._abandon, args=(client,), daemon=True).start()
            return
        self.set_state(ONLINE)
        self._send(self.status_topic, "online", 1, True)
        sub = f"commands/{self.name}/#"
        self.emit("→ SUBSCRIBE", sub, "QoS 1")
        client.subscribe(sub, 1)
        self.publish_readings()

    def _abandon(self, client) -> None:
        try:
            client.loop_stop()
            client.disconnect()
        except Exception:
            pass
        if self._client is client:
            self._client = None

    def _on_connect_fail(self, client, userdata) -> None:
        if not self._is_current(client):
            return
        if self.state == LOST:
            return
        self.set_state(LOST, f"нет связи с {self.cfg.host}:{self.cfg.port}, переподключение…")
        self.emit("ОШИБКА", "", "брокер недоступен, повторная попытка", "error")

    def _on_disconnect(self, client, userdata, *args) -> None:
        if not self._is_current(client):
            return
        if self.state in (ONLINE, CONNECTING):
            self.set_state(LOST)
            self.emit("ОШИБКА", "", "соединение потеряно, переподключение…", "error")

    def _on_subscribe(self, client, userdata, mid, granted, *extra) -> None:
        if not self._is_current(client):
            return
        codes = [int(getattr(g, "value", g)) for g in (granted if isinstance(granted, (list, tuple)) else [granted])]
        if any(c >= 128 for c in codes):
            self.emit("← SUBACK", f"commands/{self.name}/#", "подписка отклонена: нет прав", "error")
        else:
            self.emit("← SUBACK", f"commands/{self.name}/#", f"подписка принята, QoS {codes[0] if codes else 1}")

    def _send(self, topic: str, payload: str, qos: int, retain: bool) -> None:
        client = self._client
        if client is None:
            return
        flags = f"QoS {qos}" + (", retain" if retain else "")
        self.emit("→ PUBLISH", topic, f"{payload}   [{flags}]")
        client.publish(topic, payload, qos=qos, retain=retain)

    def publish_readings(self) -> None:
        if self.state != ONLINE:
            return
        with self.lock:
            readings = dict(self.current)
        now = time.time()
        for metric, value in readings.items():
            payload = json.dumps({"value": value, "unit": UNITS[metric], "ts": round(now, 3)}, ensure_ascii=False)
            self._send(self.topic(metric), payload, self.cfg.qos, False)
        self.last_publish = time.monotonic()
        self.published += 1

    def _on_message(self, client, userdata, msg) -> None:
        if not self._is_current(client):
            return
        payload = msg.payload.decode("utf-8", "replace").strip()
        self.emit("← КОМАНДА", msg.topic, payload)
        prefix = f"commands/{self.name}/"
        if not msg.topic.startswith(prefix):
            return
        self.apply_command(msg.topic[len(prefix):], payload)

    @staticmethod
    def parse_bool(payload: str) -> bool | None:
        low = payload.lower()
        if low in ("on", "1", "true", "yes", "вкл"):
            return True
        if low in ("off", "0", "false", "no", "выкл"):
            return False
        return None

    def apply_command(self, command: str, payload: str) -> str:
        result = ""
        if command == "interval":
            try:
                value = float(payload.replace(",", "."))
                if value <= 0:
                    raise ValueError
            except ValueError:
                result = f"некорректный интервал: {payload!r}"
            else:
                self.cfg.interval = max(0.5, min(3600.0, value))
                result = f"интервал отправки изменён на {self.cfg.interval:g} с"
        elif command in ("heater", "fan"):
            flag = self.parse_bool(payload)
            if flag is None:
                result = f"ожидается on/off, получено {payload!r}"
            else:
                with self.lock:
                    setattr(self.model.conditions, command, flag)
                name = "обогреватель" if command == "heater" else "вентиляция"
                result = f"{name}: {'включён' if flag else 'выключен'}"
        elif command == "ping":
            self._send(f"sensors/{self.name}/pong", "pong", 1, False)
            result = "ответ pong отправлен"
        else:
            result = f"неизвестная команда {command!r}"
        self.controls_version += 1
        self.last_command = result
        self.emit("ИТОГ", f"commands/{self.name}/{command}", result, "error" if "некоррект" in result or "ожидается" in result or "неизвестная" in result else "info")
        return result

    def tick(self, dt: float) -> None:
        with self.lock:
            self.model.step(dt)
            self.current = self.model.readings()
            for metric, value in self.current.items():
                self.history[metric].append(value)
        if self.state == ONLINE and time.monotonic() - self.last_publish >= self.cfg.interval:
            self.publish_readings()

    def set_condition(self, key: str, value) -> None:
        with self.lock:
            setattr(self.model.conditions, key, value)

    def set_manual(self, metric: str, value: float | None) -> None:
        with self.lock:
            self.model.set_manual(metric, value)

    def replace_battery(self) -> None:
        with self.lock:
            self.model.replace_battery()

    def send_now(self) -> None:
        with self.lock:
            self.current = self.model.readings()
        self.publish_readings()

    def disconnect(self) -> None:
        client = self._client
        if client is None or not self.is_active():
            self._generation += 1
            self.set_state(IDLE)
            return
        self._generation += 1
        if self.state == ONLINE:
            try:
                info = client.publish(self.status_topic, "offline", qos=1, retain=True)
                self.emit("→ PUBLISH", self.status_topic, "offline   [QoS 1, retain]")
                info.wait_for_publish(2.0)
            except Exception:
                pass
        self.emit("→ DISCONNECT", "", "штатное отключение")
        self._client = None
        try:
            client.disconnect()
            client.loop_stop()
        except Exception:
            pass
        self.set_state(IDLE)

    def drop_connection(self) -> None:
        client = self._client
        if client is None or not self.is_active():
            return
        self._generation += 1
        self._client = None
        try:
            client.loop_stop()
        except Exception:
            pass
        sock = None
        try:
            sock = client.socket()
        except Exception:
            pass
        self.emit("ОШИБКА", "", "связь оборвана без DISCONNECT: брокер должен опубликовать Last Will (offline)", "error")
        if sock is not None:
            try:
                sock.shutdown(socket.SHUT_RDWR)
            except Exception:
                pass
            try:
                sock.close()
            except Exception:
                pass
        self.set_state(IDLE, "связь оборвана (сбой)")


class Engine:
    def __init__(self) -> None:
        self.devices: dict[str, Device] = {}
        self._stop = threading.Event()
        self._thread: threading.Thread | None = None
        self._lock = threading.Lock()

    def start(self) -> None:
        if self._thread is None:
            self._thread = threading.Thread(target=self._run, daemon=True)
            self._thread.start()

    def add(self, device: Device) -> None:
        with self._lock:
            self.devices[device.name] = device

    def remove(self, name: str) -> Device | None:
        with self._lock:
            return self.devices.pop(name, None)

    def snapshot(self) -> list[Device]:
        with self._lock:
            return list(self.devices.values())

    def _run(self) -> None:
        next_tick = time.monotonic()
        while not self._stop.is_set():
            next_tick += TICK
            for device in self.snapshot():
                try:
                    device.tick(TICK)
                except Exception as exc:
                    device.emit("ОШИБКА", "", f"сбой модели: {exc}", "error")
            delay = next_tick - time.monotonic()
            if delay > 0:
                self._stop.wait(delay)
            else:
                next_tick = time.monotonic()

    def stop(self) -> None:
        self._stop.set()

    def shutdown(self) -> None:
        for device in self.snapshot():
            try:
                device.disconnect()
            except Exception:
                pass
        self._stop.set()
