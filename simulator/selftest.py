from __future__ import annotations

import argparse
import http.cookiejar
import json
import os
import sys
import threading
import time
import urllib.request

import paho.mqtt.client as mqtt

from device import ERROR, IDLE, ONLINE, Device, DeviceConfig, Engine, Event, api_version_kwargs


class Panel:
    def __init__(self, base: str, user: str, password: str) -> None:
        self.base = base
        jar = http.cookiejar.CookieJar()
        self.opener = urllib.request.build_opener(urllib.request.HTTPCookieProcessor(jar))
        self.call("POST", "/api/auth/login", {"username": user, "password": password})

    def call(self, method: str, path: str, body: dict | None = None) -> dict:
        data = json.dumps(body).encode() if body is not None else None
        req = urllib.request.Request(self.base + path, data=data, method=method)
        req.add_header("Content-Type", "application/json")
        req.add_header("X-Requested-With", "mqttmon")
        with self.opener.open(req, timeout=10) as resp:
            raw = resp.read()
        return json.loads(raw) if raw else {}

    def create_device_user(self, name: str, password: str) -> None:
        self.call(
            "PUT",
            f"/api/users/{name}",
            {
                "password": password,
                "role": "device",
                "acl": [
                    {"pattern": f"sensors/{name}/#", "access": "readwrite"},
                    {"pattern": f"commands/{name}/#", "access": "read"},
                ],
            },
        )

    def delete_user(self, name: str) -> None:
        try:
            self.call("DELETE", f"/api/users/{name}")
        except Exception:
            pass

    def send_command(self, device: str, command: str, payload: str) -> None:
        self.call("POST", "/api/publish", {"topic": f"commands/{device}/{command}", "payload": payload, "qos": 1, "retain": False})


class Watcher:
    def __init__(self, host: str, port: int, user: str, password: str) -> None:
        self.messages: list[tuple[float, str, str]] = []
        self.lock = threading.Lock()
        self.client = mqtt.Client(client_id="selftest-watcher", protocol=mqtt.MQTTv311, **api_version_kwargs())
        self.client.username_pw_set(user, password)
        self.client.on_message = self._on_message
        self.ready = threading.Event()
        self.client.on_connect = self._on_connect
        self.client.connect(host, port, 30)
        self.client.loop_start()

    def _on_connect(self, client, userdata, flags, rc, *args) -> None:
        code = getattr(rc, "value", rc)
        if code == 0:
            client.subscribe("sensors/#", 1)
            self.ready.set()

    def _on_message(self, client, userdata, msg) -> None:
        with self.lock:
            self.messages.append((time.time(), msg.topic, msg.payload.decode("utf-8", "replace")))

    def find(self, topic: str, since: float = 0.0) -> list[tuple[float, str]]:
        with self.lock:
            return [(t, p) for t, tp, p in self.messages if tp == topic and t >= since]

    def last_value(self, topic: str) -> float | None:
        found = self.find(topic)
        if not found:
            return None
        return json.loads(found[-1][1])["value"]

    def wait_for(self, predicate, timeout: float) -> bool:
        deadline = time.time() + timeout
        while time.time() < deadline:
            if predicate():
                return True
            time.sleep(0.1)
        return predicate()

    def stop(self) -> None:
        self.client.disconnect()
        self.client.loop_stop()


class Runner:
    def __init__(self) -> None:
        self.failed = 0
        self.total = 0

    def check(self, title: str, ok: bool, detail: str = "") -> None:
        self.total += 1
        if not ok:
            self.failed += 1
        mark = "OK  " if ok else "FAIL"
        print(f"[{mark}] {title}" + (f"  ({detail})" if detail else ""), flush=True)


def main() -> int:
    ap = argparse.ArgumentParser()
    ap.add_argument("--host", default=os.environ.get("SIM_HOST", "localhost"))
    ap.add_argument("--port", type=int, default=int(os.environ.get("SIM_PORT", "1883")))
    ap.add_argument("--http", type=int, default=int(os.environ.get("SIM_HTTP", "8080")))
    ap.add_argument("--admin-user", default=os.environ.get("MQTTMON_ADMIN_USER", "admin"))
    ap.add_argument("--admin", default=os.environ.get("MQTTMON_ADMIN_PASSWORD", "adminadmin1"))
    ap.add_argument("--sensors-password", default=os.environ.get("SENSORS_PASSWORD", "sensorspass1"))
    args = ap.parse_args()

    run = Runner()
    events: list[Event] = []
    panel = Panel(f"http://{args.host}:{args.http}", args.admin_user, args.admin)
    names = {"simroom": "pass-simroom-1", "simmeter": "pass-simmeter-1"}
    for name, pw in names.items():
        panel.create_device_user(name, pw)

    watcher_user = "selftestwatch"
    panel.call("PUT", f"/api/users/{watcher_user}", {"password": args.sensors_password, "role": "viewer", "acl": [{"pattern": "sensors/#", "access": "read"}]})
    watcher = Watcher(args.host, args.port, watcher_user, args.sensors_password)
    run.check("наблюдатель подключился к брокеру", watcher.ready.wait(5))

    engine = Engine()
    engine.start()

    def make(name: str, kind: str, interval: float) -> Device:
        cfg = DeviceConfig(name=name, kind=kind, host=args.host, port=args.port, username=name, password=names[name], interval=interval)
        dev = Device(cfg, events.append)
        engine.add(dev)
        return dev

    room = make("simroom", "room", 1.0)
    meter = make("simmeter", "meter", 1.0)
    room.connect()
    meter.connect()
    run.check("устройство room в сети", room.wait_state({ONLINE, ERROR}, 8) and room.state == ONLINE, room.state_text)
    run.check("устройство meter в сети", meter.wait_state({ONLINE, ERROR}, 8) and meter.state == ONLINE, meter.state_text)

    ok = watcher.wait_for(lambda: watcher.find("sensors/simroom/status") and watcher.find("sensors/simroom/temperature"), 5)
    run.check("статус online и показания дошли до подписчика", bool(ok))
    status = watcher.find("sensors/simroom/status")
    run.check("статус retained 'online'", bool(status) and status[-1][1] == "online")
    payload = json.loads(watcher.find("sensors/simroom/temperature")[-1][1])
    run.check("формат payload {value, unit, ts}", set(payload) == {"value", "unit", "ts"} and payload["unit"] == "°C", str(payload))

    watcher.wait_for(lambda: all(watcher.last_value(t) is not None for t in ("sensors/simroom/co2", "sensors/simmeter/power", "sensors/simmeter/voltage")), 6)
    base_temp = watcher.last_value("sensors/simroom/temperature")
    base_co2 = watcher.last_value("sensors/simroom/co2")
    base_power = watcher.last_value("sensors/simmeter/power")
    base_volt = watcher.last_value("sensors/simmeter/voltage")
    room.set_condition("heater", True)
    room.set_condition("people", 4)
    meter.set_condition("kettle", True)
    meter.set_condition("voltage_sag", 20.0)
    ok = watcher.wait_for(lambda: (watcher.last_value("sensors/simroom/co2") or 0) > base_co2 + 400, 30)
    run.check("CO2 растёт при людях в комнате", ok, f"{base_co2} -> {watcher.last_value('sensors/simroom/co2')}")
    new_temp = watcher.last_value("sensors/simroom/temperature")
    run.check("температура растёт при обогревателе", new_temp > base_temp + 0.8, f"{base_temp} -> {new_temp}")
    run.check("motion=1 при людях", watcher.wait_for(lambda: watcher.last_value("sensors/simroom/motion") == 1, 8))
    new_power = watcher.last_value("sensors/simmeter/power")
    run.check("мощность растёт при включённом чайнике", new_power > base_power + 1500, f"{base_power} -> {new_power}")
    new_volt = watcher.last_value("sensors/simmeter/voltage")
    run.check("напряжение падает при просадке", new_volt < base_volt - 10, f"{base_volt} -> {new_volt}")

    room.set_manual("temperature", 33.3)
    ok = watcher.wait_for(lambda: watcher.last_value("sensors/simroom/temperature") == 33.3, 5)
    run.check("ручное значение температуры 33.3 доходит до брокера", ok)
    room.set_manual("temperature", None)

    since = time.time()
    panel.send_command("simroom", "interval", "3")
    ok = watcher.wait_for(lambda: room.cfg.interval == 3.0, 5)
    run.check("команда interval=3 применена", ok, f"interval={room.cfg.interval}")
    time.sleep(10.5)
    count = len(watcher.find("sensors/simroom/co2", since + 1.0))
    run.check("публикации стали реже (интервал 3 с)", 2 <= count <= 4, f"{count} сообщений за ~9.5 с")

    room.set_condition("heater", False)
    panel.send_command("simroom", "heater", "on")
    run.check("команда heater on включает обогреватель", watcher.wait_for(lambda: room.model.conditions.heater, 5))
    panel.send_command("simroom", "fan", "on")
    run.check("команда fan on включает вентиляцию", watcher.wait_for(lambda: room.model.conditions.fan, 5))
    panel.send_command("simroom", "ping", "")
    run.check("команда ping даёт sensors/simroom/pong", watcher.wait_for(lambda: bool(watcher.find("sensors/simroom/pong")), 5))
    run.check("команды попали в журнал", sum(1 for e in events if e.direction == "← КОМАНДА") >= 4)
    run.check("публикации попали в журнал", any(e.direction == "→ PUBLISH" and "temperature" in e.topic for e in events))

    since = time.time()
    meter.drop_connection()
    ok = watcher.wait_for(lambda: any(p == "offline" for t, p in watcher.find("sensors/simmeter/status", since)), 6)
    run.check("обрыв связи: брокер опубликовал Last Will offline", ok)
    run.check("состояние после обрыва: не в сети", meter.state == IDLE and "оборвана" in meter.state_text, meter.state_text)

    since = time.time()
    room.disconnect()
    ok = watcher.wait_for(lambda: any(p == "offline" for t, p in watcher.find("sensors/simroom/status", since)), 4)
    run.check("штатное отключение публикует offline", ok)
    run.check("состояние после отключения: не подключено", room.state == IDLE, room.state_text)

    bad = DeviceConfig(name="simroom", kind="room", host=args.host, port=args.port, username="simroom", password="wrong-password")
    bad_dev = Device(bad, events.append)
    bad_dev.connect()
    bad_dev.wait_state({ONLINE, ERROR}, 8)
    run.check("неверный пароль даёт понятную ошибку", bad_dev.state == ERROR and "неверный логин или пароль" in bad_dev.state_text, bad_dev.state_text)

    dead = DeviceConfig(name="simroom", kind="room", host=args.host, port=args.port + 7, username="simroom", password="x")
    dead_dev = Device(dead, events.append)
    dead_dev.connect()
    dead_dev.wait_state({ONLINE, ERROR}, 8)
    run.check("недоступный брокер даёт понятную ошибку", dead_dev.state == ERROR and "недоступен" in dead_dev.state_text, dead_dev.state_text)

    engine.shutdown()
    watcher.stop()
    for name in [*names, watcher_user]:
        panel.delete_user(name)

    print(f"\nИтог: {run.total - run.failed}/{run.total} проверок пройдено")
    return 1 if run.failed else 0


if __name__ == "__main__":
    sys.exit(main())
