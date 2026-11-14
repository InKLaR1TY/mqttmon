#!/usr/bin/env python3
"""Сценарии для ручной проверки mqttmon без физических датчиков.

Каждый сценарий воспроизводит одну ситуацию (протечка, обрыв связи, скачок
температуры, мусор в данных, попытка взлома, нагрузка...) и печатает, что
именно нужно увидеть в веб-панели.

    python scenarios.py list
    python scenarios.py leak
    docker compose --profile demo run --rm scenarios leak
"""
from __future__ import annotations

import argparse
import json
import os
import random
import socket
import sys
import threading
import time

import paho.mqtt.client as mqtt

HOST = os.environ.get("MQTT_HOST", "localhost")
PORT = int(os.environ.get("MQTT_PORT", "1883"))
USER = os.environ.get("MQTT_USERNAME", "sensors")
PASSWORD = os.environ.get("MQTT_PASSWORD", "")


def say(text: str) -> None:
    print(time.strftime("%H:%M:%S"), text, flush=True)


def check(*lines: str) -> None:
    print("\n  Что проверить в панели (http://localhost:8080):", flush=True)
    for line in lines:
        print("   •", line, flush=True)
    print(flush=True)


def reading(value, unit: str = "") -> str:
    payload = {"value": value, "ts": round(time.time(), 3)}
    if unit:
        payload["unit"] = unit
    return json.dumps(payload, ensure_ascii=False)


class Device:
    """Одно эмулируемое устройство: отдельное MQTT-подключение с Last Will."""

    def __init__(self, place: str, user: str = USER, password: str = PASSWORD,
                 clean: bool = True, client_id: str | None = None, will: bool = True):
        self.base = f"sensors/{place}"
        self.connected = threading.Event()
        self.rc = None
        self.messages: list[mqtt.MQTTMessage] = []
        self.c = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, client_id=client_id or f"scn-{place}",
                             clean_session=clean, protocol=mqtt.MQTTv311)
        if user:
            self.c.username_pw_set(user, password)
        if will:
            self.c.will_set(f"{self.base}/status", "offline", qos=1, retain=True)
        self.c.on_connect = self._on_connect
        self.c.on_message = lambda c, u, m: self.messages.append(m)

    def _on_connect(self, client, userdata, flags, rc, props):
        self.rc = rc
        if not rc.is_failure:
            self.connected.set()

    def connect(self, keepalive: int = 30, announce: bool = True) -> bool:
        self.c.connect(HOST, PORT, keepalive=keepalive)
        self.c.loop_start()
        deadline = time.time() + 5
        while time.time() < deadline and self.rc is None:
            time.sleep(0.05)
        if not self.connected.is_set():
            self.c.loop_stop()
            return False
        if announce:
            self.publish("status", "online", retain=True)
        return True

    def publish(self, metric: str, payload, qos: int = 1, retain: bool = False):
        info = self.c.publish(f"{self.base}/{metric}", payload, qos=qos, retain=retain)
        if qos:
            info.wait_for_publish(5)
        return info

    def disconnect(self, say_offline: bool = True):
        if say_offline:
            self.publish("status", "offline", retain=True)
        self.c.disconnect()
        self.c.loop_stop()

    def crash(self):
        """Обрыв связи без DISCONNECT: брокер должен сам опубликовать Last Will."""
        sock = self.c.socket()
        self.c.loop_stop()  # сначала остановить сетевой поток, иначе paho переподключится сам
        if sock is not None:
            try:
                sock.shutdown(socket.SHUT_RDWR)
            except OSError:
                pass
            sock.close()


def need(dev: Device, what: str) -> Device:
    if not dev.connect():
        sys.exit(f"Не удалось подключиться ({what}): {dev.rc}. Проверьте MQTT_PASSWORD (= SENSORS_PASSWORD из .env).")
    return dev


# ---------------------------------------------------------------- scenarios


def sc_leak(a):
    """Протечка в ванной: датчик срабатывает, через --hold секунд снова «сухо»."""
    d = need(Device("bathroom"), "bathroom")
    d.publish("temperature", reading(24.1, "°C"))
    d.publish("leak", reading(False))
    say("bathroom: сухо")
    time.sleep(3)
    d.publish("leak", reading(True))
    say(f"bathroom: ПРОТЕЧКА ({a.hold} с)")
    check("карточка sensors/bathroom: «Протечка» — красный бейдж «ПРОТЕЧКА»",
          f"через {a.hold} с бейдж сменится на зелёный «сухо»",
          "щелчок по метрике «Протечка» — на графике ступенька 0 → 1 → 0")
    time.sleep(a.hold)
    d.publish("leak", reading(False))
    say("bathroom: сухо")
    time.sleep(1)
    d.disconnect()


def sc_crash(a):
    """Устройство «пропадает» без DISCONNECT (выдернули питание)."""
    d = need(Device("garage", client_id="scn-garage"), "garage")
    for i in range(5):
        d.publish("temperature", reading(round(random.uniform(8, 10), 1), "°C"))
        time.sleep(1)
    say("garage: обрыв связи без DISCONNECT")
    d.crash()
    check("карточка sensors/garage: статус «в сети» сменился на «не в сети»",
          "это сообщение опубликовал сам брокер (Last Will) — устройство уже не могло",
          "«Клиенты»: scn-garage исчез из онлайн; «Брокер»: счётчик подключений вырос")
    time.sleep(2)
    watch = need(Device("watcher", will=False, client_id="scn-watcher"), "watcher")
    watch.c.subscribe("sensors/garage/status", 1)
    time.sleep(1.5)
    got = [m.payload.decode() for m in watch.messages]
    say(f"retained-статус sensors/garage/status сейчас: {got[-1] if got else '—'}")
    watch.disconnect(say_offline=False)


def sc_graceful(a):
    """Корректное отключение: устройство само пишет offline, Last Will не нужен."""
    d = need(Device("hallway"), "hallway")
    d.publish("motion", reading(True))
    time.sleep(2)
    d.publish("motion", reading(False))
    say("hallway: штатное отключение (DISCONNECT)")
    d.disconnect()
    check("карточка sensors/hallway: «не в сети» — опубликовано самим устройством",
          "в журнале брокера (docker compose logs broker): graceful=true, без «publishing last will»")


def sc_spike(a):
    """Перегрев серверной: нормальная температура, всплеск до 85 °C, возврат."""
    d = need(Device("server_room"), "server_room")
    check("откройте sensors/server_room → «Температура», интервал «15 мин»",
          "на графике плато ~22 °C, затем пик до ~85 °C и возврат",
          "статистика над графиком: максимум ≈ 85")
    for phase, (lo, hi, sec) in [("норма", (21.5, 22.5, 20)), ("ПЕРЕГРЕВ", (80, 86, a.hold)), ("норма", (21.5, 22.5, 20))]:
        say(f"server_room: {phase}")
        for _ in range(sec):
            d.publish("temperature", reading(round(random.uniform(lo, hi), 1), "°C"))
            time.sleep(1)
    d.disconnect()


def sc_garbage(a):
    """Некорректные данные: брокер не должен падать, панель — ломаться."""
    d = need(Device("broken_sensor"), "broken_sensor")
    samples = [
        ("temperature", "не число"),
        ("temperature", '{"temp": 21}'),
        ("temperature", '{"value": "NaN"}'),
        ("temperature", "NaN"),
        ("temperature", "<script>alert(1)</script>"),
        ("raw", bytes(range(0, 32))),
        ("temperature", "21.7"),
    ]
    for metric, payload in samples:
        d.publish(metric, payload)
        say(f"broken_sensor/{metric} ← {payload!r}")
        time.sleep(0.5)
    say("пакет 300 КиБ (больше лимита 256 КиБ) — брокер должен закрыть соединение")
    dropped = threading.Event()
    d.c.on_disconnect = lambda *args: dropped.set()
    d.c.publish(f"{d.base}/firmware", b"x" * 300 * 1024, qos=0)
    dropped.wait(5)
    say(f"соединение после огромного пакета: {'закрыто брокером (так и должно быть)' if dropped.is_set() else 'НЕ закрыто?!'}")
    d.c.loop_stop()
    check("карточка sensors/broken_sensor: нечисловые значения показаны текстом, последнее — 21,7",
          "строка <script> выведена как текст, никакого всплывающего окна (защита от XSS)",
          "«Брокер» → «Ошибок протокола» увеличился на 1 (огромный пакет)",
          "сам брокер работает: остальные датчики обновляются")


def sc_retain(a):
    """Retained-сообщение: новый подписчик сразу получает последнее значение."""
    d = need(Device("config", will=False), "config")
    version = f"v1.{random.randint(0, 9)}.{random.randint(0, 9)}"
    d.publish("firmware", version, retain=True)
    say(f"config/firmware = {version} (retained)")
    d.disconnect(say_offline=False)
    time.sleep(1)
    late = need(Device("late_subscriber", will=False, client_id="scn-late"), "late")
    late.c.subscribe("sensors/config/firmware", 1)
    time.sleep(1.5)
    got = [(m.payload.decode(), m.retain) for m in late.messages]
    say(f"новый подписчик получил: {got}")
    late.disconnect(say_offline=False)
    check("«Топики»: у sensors/config/firmware метка retain",
          "администратор может сбросить retain кнопкой в строке топика")


def sc_flap(a):
    """«Моргающее» устройство: связь рвётся и восстанавливается."""
    for i in range(a.count):
        d = need(Device("weak_wifi", client_id="scn-weak-wifi"), "weak_wifi")
        d.publish("rssi", reading(-random.randint(70, 90), "dBm"))
        say(f"weak_wifi: подключение {i + 1}/{a.count}")
        time.sleep(2)
        d.crash()
        time.sleep(2)
    check("карточка sensors/weak_wifi статус прыгает «в сети» / «не в сети»",
          "«Клиенты» обновляются сами при каждом подключении/отключении",
          "«Брокер» → «Подключений с запуска» вырос на число переподключений")


def sc_security(a):
    """Попытки нарушить защиту: чужой пароль, аноним, запрещённые топики."""
    for i in range(3):
        d = Device("intruder", user="intruder", password=f"guess{i}", will=False, client_id=f"scn-intruder-{i}")
        ok = d.connect(announce=False)
        say(f"вход intruder с неверным паролем: {'УСПЕХ?!' if ok else f'отказ ({d.rc})'}")
    anon = Device("anon", user="", will=False, client_id="scn-anon")
    ok = anon.connect(announce=False)
    say(f"анонимное подключение: {'УСПЕХ?!' if ok else f'отказ ({anon.rc})'}")
    d = need(Device("legit", will=False, client_id="scn-legit"), "legit")
    d.c.publish("admin/backdoor", "hack", qos=1).wait_for_publish(5)
    say("публикация в чужой топик admin/backdoor: брокер подтвердил и молча отбросил (ACL)")
    res = {}
    d.c.on_subscribe = lambda c, u, mid, rcs, p: res.setdefault("rc", rcs)
    d.c.subscribe("#", 0)
    time.sleep(1)
    say(f"подписка на «#» (всё подряд): {res.get('rc')} — ожидается отказ")
    d.disconnect(say_offline=False)
    check("«Брокер» → «Безопасность»: неудачных аутентификаций +4, отказов ACL +2",
          "топика admin/backdoor нет в «Топиках» — сообщение не прошло",
          "журнал брокера: «authentication failed», «publish denied by ACL», «subscribe denied by ACL»",
          "после 10 неверных паролей подряд пара IP+имя блокируется на 5 минут")


def sc_burst(a):
    """Нагрузка: много устройств одновременно."""
    devices = []
    say(f"подключаю {a.devices} устройств…")
    for i in range(a.devices):
        d = Device(f"load_{i:04d}", client_id=f"scn-load-{i}")
        if d.connect(announce=False):
            devices.append(d)
    say(f"подключено {len(devices)}; публикую {a.rate} сообщ/с с каждого в течение {a.duration} с")
    check(f"шапка и «Датчики»: «Клиенты онлайн» ≈ {len(devices)} + обычные устройства",
          f"входящих ≈ {len(devices) * a.rate} сообщ/с; «Брокер» — графики нагрузки и памяти",
          "панель остаётся отзывчивой (обновления объединяются раз в 0,5 с)")
    end = time.time() + a.duration
    while time.time() < end:
        t0 = time.time()
        for d in devices:
            d.c.publish(f"{d.base}/temperature", reading(round(random.uniform(18, 26), 1), "°C"), qos=0)
        time.sleep(max(0, 1 / a.rate - (time.time() - t0)))
    for d in devices:
        d.c.disconnect()
        d.c.loop_stop()
    say("нагрузка снята")


def sc_offline_commands(a):
    """Постоянная сессия: команды, отправленные пока устройство офлайн, доходят после подключения."""
    cid = "lamp-1"
    d = need(Device("lamp", client_id=cid, clean=False), "lamp")
    d.c.subscribe(f"commands/{cid}", 1)
    time.sleep(1)
    d.disconnect()
    say(f"лампа офлайн на {a.hold} с (сессия сохранена брокером)")
    check(f"сейчас откройте «Публикация», топик commands/{cid}, QoS 1, данные например «on», и нажмите «Опубликовать» (можно несколько раз)",
          "«Клиенты» → lamp-1 «офлайн», в колонке «Очередь» — число ваших команд")
    time.sleep(a.hold)
    d2 = Device("lamp", client_id=cid, clean=False)
    need(d2, "lamp")
    time.sleep(2)
    got = [m.payload.decode() for m in d2.messages]
    say(f"после подключения лампа получила накопленные команды: {got or 'нет (вы ничего не отправили?)'}")
    d2.c.unsubscribe(f"commands/{cid}")
    d2.disconnect()


def sc_watch(a):
    """Подписаться и печатать сообщения (как mosquitto_sub)."""
    d = need(Device("watcher", will=False, client_id=f"scn-watch-{random.randint(0, 9999)}"), "watcher")
    d.c.on_message = lambda c, u, m: print(time.strftime("%H:%M:%S"), m.topic, m.payload[:120].decode(errors="replace"), flush=True)
    d.c.subscribe(a.filter, 0)
    say(f"слушаю {a.filter} (Ctrl+C — выход)")
    try:
        while True:
            time.sleep(1)
    except KeyboardInterrupt:
        d.disconnect(say_offline=False)


def sc_all(a):
    """Все сценарии подряд (кроме нагрузки и команд)."""
    for name in ["leak", "spike", "crash", "graceful", "retain", "flap", "garbage", "security"]:
        print(f"\n=== {name}: {SCENARIOS[name].__doc__}", flush=True)
        SCENARIOS[name](a)
        time.sleep(3)


SCENARIOS = {
    "leak": sc_leak, "crash": sc_crash, "graceful": sc_graceful, "spike": sc_spike,
    "garbage": sc_garbage, "retain": sc_retain, "flap": sc_flap, "security": sc_security,
    "burst": sc_burst, "commands": sc_offline_commands, "watch": sc_watch, "all": sc_all,
}


def main():
    p = argparse.ArgumentParser(description="Сценарии проверки mqttmon")
    p.add_argument("scenario", choices=["list", *SCENARIOS])
    p.add_argument("--hold", type=int, default=20, help="длительность события, с (leak, spike, commands)")
    p.add_argument("--count", type=int, default=5, help="число переподключений (flap)")
    p.add_argument("--devices", type=int, default=200, help="число устройств (burst)")
    p.add_argument("--rate", type=float, default=2, help="сообщений в секунду с устройства (burst)")
    p.add_argument("--duration", type=int, default=60, help="длительность нагрузки, с (burst)")
    p.add_argument("--filter", default="sensors/#", help="фильтр топиков (watch)")
    a = p.parse_args()
    if a.scenario == "list":
        for name, fn in SCENARIOS.items():
            print(f"  {name:9} {fn.__doc__}")
        return
    print(f"=== {a.scenario}: {SCENARIOS[a.scenario].__doc__}", flush=True)
    SCENARIOS[a.scenario](a)


if __name__ == "__main__":
    main()
