# Руководство пользователя mqttmon

## 1. Что это и из чего состоит

`mqttmon` — один исполняемый файл (и Docker-образ ~23 МБ), в котором работают:

* **MQTT-брокер** — принимает подключения датчиков по протоколу MQTT 3.1.1 (порт 1883, по TLS — 8883) и пересылает сообщения подписчикам;
* **хранилище** — сохраняет показания в базу SQLite (`/data/mqttmon.db`) для графиков истории;
* **веб-панель** — показывает текущие значения датчиков, графики, список клиентов и топиков (порт 8080).

Датчик публикует значение в *топик* — строку вида `sensors/kitchen/temperature`. Панель группирует топики по
«устройствам» (всё до последнего `/`: `sensors/kitchen`) и показывает каждую метрику (последний уровень: `temperature`).

## 2. Установка и запуск

### 2.1. Требования

* Docker Engine 20.10+ / Docker Desktop с Docker Compose v2 (для TLS-оверлея нужна v2.24.4+ — тег `!override`);
* команды в руководстве написаны для bash (Linux, macOS, WSL, Git Bash на Windows); в PowerShell переменные
  задаются иначе (`$env:EMU_DEVICES=300`), а вместо `$(date +%F)` подставьте дату вручную;
* 1 ядро CPU и 128 МБ ОЗУ хватает для десятков датчиков; для 1 000+ подключений — от 256 МБ;
* открытые порты 1883 (MQTT) и 8080 (панель).

По умолчанию compose публикует панель только на `127.0.0.1:8080`: она работает по HTTP, и пароль администратора
нельзя передавать по сети открытым текстом. Чтобы открыть панель с других компьютеров, включите HTTPS
(`docker-compose.tls.yml`, см. [SECURITY.md](SECURITY.md)) или в доверенной сети задайте в `.env`
`MQTTMON_PANEL_BIND=0.0.0.0`. Порт MQTT 1883 доступен из сети всегда — к нему подключаются датчики.

### 2.2. Запуск через Docker Compose (рекомендуется)

```bash
cp .env.example .env
# отредактируйте .env: SENSORS_PASSWORD (обязательно, не короче 8 символов), MQTTMON_ADMIN_PASSWORD
docker compose up -d --build                  # брокер с панелью
docker compose --profile demo up -d --build   # + эмулятор 7 устройств
```

Проверка:

```bash
docker compose ps        # STATUS должен быть "healthy"
docker compose logs broker
```

Остановка: `docker compose down` (данные сохраняются в томе `mqttmon-data`); полная очистка вместе с данными:
`docker compose down -v`.

### 2.3. Запуск одного контейнера

```bash
docker build -t mqttmon:1.0.0 .
docker run -d --name mqttmon --restart unless-stopped \
  -p 1883:1883 -p 8080:8080 -v mqttmon-data:/data \
  -e MQTTMON_ADMIN_PASSWORD='Надёжный-Пароль-2026' \
  mqttmon:1.0.0
```

Если `MQTTMON_ADMIN_PASSWORD` не задан, при первом запуске создаётся администратор `admin` со случайным паролем.
Пароль в журнал не выводится — он записывается в файл `/data/initial_admin_password`:

```bash
docker cp mqttmon:/data/initial_admin_password ./admin-password.txt         # для docker run
docker compose cp broker:/data/initial_admin_password ./admin-password.txt  # для compose
```

После входа смените пароль в разделе «Пользователи» и удалите скопированный файл.

> `MQTTMON_ADMIN_PASSWORD` действует **только при первом запуске**, когда в базе ещё нет администратора.
> Изменение переменной позже пароль не меняет — меняйте его в панели (или удалите том с данными, начав с нуля).

### 2.4. Запуск без Docker

Нужны Go 1.24+ и Node.js 20+:

```bash
cd web && npm ci && npm run build && cd ..
go build -o mqttmon ./cmd/mqttmon
./mqttmon --data-dir ./data --admin-password 'Надёжный-Пароль-2026'
```

## 3. Подключение датчиков

### 3.1. Учётная запись для датчиков

По умолчанию анонимные подключения запрещены. Датчикам нужна учётная запись с ролью **device** («Устройство»).
В docker compose такая запись `sensors` создаётся из файла `config/users.json` с паролем из `SENSORS_PASSWORD`;
ей разрешено писать в `sensors/#` и читать `commands/#`. Свои учётные записи создаются в панели:
**Пользователи → Добавить**, роль «Устройство», правила ACL, например:

| Шаблон | Доступ | Смысл |
|---|---|---|
| `sensors/%u/#` | чтение и запись | каждый датчик пишет только в свою ветку (`%u` = имя пользователя) |
| `commands/%c` | чтение | получать команды по своему client ID (`%c`) |

### 3.2. Формат данных

Брокер пересылает любые данные без изменений. Чтобы панель строила графики, payload должен содержать число:

| Формат | Пример | Значение |
|---|---|---|
| число | `23.5` | 23.5 |
| логическое | `true` / `false`, `on` / `off`, `open` / `closed`, `online` / `offline` | 1 / 0 |
| JSON | `{"value": 23.5, "unit": "°C"}` | 23.5, единица «°C» |
| JSON (сокр.) | `{"v": 1}` или `{"val": 1}` | 1 |

Нечисловые сообщения тоже сохраняются и видны в таблице последних сообщений.

Рекомендуемая схема топиков: `sensors/<место>/<метрика>`, статус устройства — `sensors/<место>/status`
(`online` при подключении, `offline` через Last Will). Для метрик `temperature`, `humidity`, `pressure`, `co2`, `light`,
`soil_moisture`, `battery`, `power`, `voltage`, `status` панель показывает русские названия, для `door`, `leak`,
`motion` — состояния «открыта / закрыта», «протечка / сухо», «движение / нет движения».

### 3.3. Командная строка (mosquitto-clients)

```bash
# публикация
mosquitto_pub -h localhost -p 1883 -u sensors -P "$SENSORS_PASSWORD" \
  -t sensors/kitchen/temperature -m '{"value": 22.4, "unit": "°C"}'
# подписка на всё, что разрешено учётной записи
mosquitto_sub -h localhost -u sensors -P "$SENSORS_PASSWORD" -t 'sensors/#' -v
# через TLS
mosquitto_pub -h my-server.local -p 8883 --cafile certs/ca.crt -u sensors -P "$SENSORS_PASSWORD" -t sensors/x/t -m 1
```

### 3.4. Python (paho-mqtt 2.x)

```python
import json, time, paho.mqtt.client as mqtt

c = mqtt.Client(mqtt.CallbackAPIVersion.VERSION2, client_id="kitchen-1")
c.username_pw_set("sensors", "пароль")
c.will_set("sensors/kitchen/status", "offline", qos=1, retain=True)   # Last Will
c.connect("localhost", 1883, keepalive=30)
c.loop_start()
c.publish("sensors/kitchen/status", "online", qos=1, retain=True)
while True:
    c.publish("sensors/kitchen/temperature", json.dumps({"value": 22.4, "unit": "°C"}), qos=1)
    time.sleep(5)
```

### 3.5. ESP32 (Arduino, библиотека PubSubClient)

Для ESP8266 замените `#include <WiFi.h>` на `#include <ESP8266WiFi.h>` и `temperatureRead()` на чтение своего датчика.

```cpp
#include <WiFi.h>
#include <PubSubClient.h>

WiFiClient net;
PubSubClient mqtt(net);

void setup() {
  WiFi.begin("ssid", "wifi-password");
  while (WiFi.status() != WL_CONNECTED) delay(500);
  mqtt.setServer("192.168.1.10", 1883);          // адрес компьютера с mqttmon
}

void loop() {
  if (!mqtt.connected()) {
    // client id, user, password, will topic, will qos, will retain, will message
    if (!mqtt.connect("esp32-hall", "sensors", "пароль", "sensors/hall/status", 1, true, "offline")) {
      delay(5000);           // mqtt.state() содержит код ошибки (например, 4 — неверный пароль)
      return;
    }
    mqtt.publish("sensors/hall/status", "online", true);
  }
  mqtt.loop();
  static unsigned long t = 0;
  if (millis() - t > 10000) {
    t = millis();
    char buf[48];
    snprintf(buf, sizeof buf, "{\"value\": %.1f, \"unit\": \"°C\"}", temperatureRead());
    mqtt.publish("sensors/hall/temperature", buf);
  }
}
```

### 3.6. Эмулятор датчиков

Эмулятор публикует правдоподобные показания (суточный ход температуры, влажность, CO₂, давление, освещённость,
протечка, дверь, движение, заряд батареи). Каждое устройство — отдельное MQTT-подключение с Last Will.

```bash
docker compose --profile demo up -d                    # 7 устройств раз в 2 с
EMU_DEVICES=300 EMU_INTERVAL=5 docker compose --profile demo up -d emulator   # 300 устройств
# без Docker:
pip install -r emulator/requirements.txt
python emulator/sensor_emulator.py --host localhost --username sensors --password <пароль> --devices 50 --interval 1
```

Параметры: `--devices N` (0 — стандартный набор из 7), `--interval` (с), `--qos 0|1`, `--retain`, `--tls --ca certs/ca.crt`,
`--duration` (с), `--prefix` (префикс топиков).

## 4. Работа с панелью

Вход — `http://localhost:8080` (или `https://<сервер>:8443` в режиме TLS). Роли: **Администратор** — всё;
**Наблюдатель** — только просмотр и только топиков, разрешённых его ACL на чтение; учётные записи **Устройство** в панель не входят.

| Раздел | Назначение |
|---|---|
| **Датчики** | сводка (клиенты онлайн, сообщений/с, подписки, объём истории, время работы) и карточки устройств: текущее значение, мини-график, давность обновления, частота сообщений. Карточка тускнеет, если данных нет более 5 минут; бейдж «в сети / не в сети» берётся из топика `…/status`. Щелчок по метрике открывает её историю |
| **История метрики** | график среднего значения с полосой min–max за 15 мин, 1 ч, 6 ч, 24 ч, 7 и 30 дней; минимум, среднее, максимум и число измерений; таблица последних 50 сообщений. Администратор может сбросить retained-сообщение и удалить историю топика |
| **Топики** | все топики с последним значением, частотой, количеством сообщений и источником |
| **Клиенты** | подключённые клиенты и сохранённые офлайн-сессии: адрес, протокол, keep alive, подписки, счётчики сообщений, очередь. Администратор может отключить клиента или удалить офлайн-сессию |
| **Брокер** | тренды нагрузки, счётчики, события безопасности (неудачные входы, отказы ACL, ошибки протокола), состояние хранилища |
| **Публикация** | отправка сообщения в любой топик (проверка подписок, команды устройствам) |
| **Пользователи** | создание, изменение и удаление учётных записей, роли и правила ACL. После изменения пароля или прав активные MQTT-подключения пользователя разрываются, чтобы они переподключились с новыми правами |

Данные на панели обновляются в реальном времени через WebSocket (раз в 0,5 с); зелёная точка в шапке — соединение активно.
Сессия панели действует 12 часов; после перезапуска брокера нужно войти заново.

## 5. Обслуживание

### 5.1. Резервное копирование

Все данные (история, пользователи, retained-сообщения) — в томе `/data`. Пример копирования без остановки
(SQLite в режиме WAL):

```bash
docker run --rm -v mqttmon_mqttmon-data:/data -v "$PWD":/backup alpine \
  tar czf /backup/mqttmon-backup-$(date +%F).tgz -C /data .
```

Том `mqttmon_mqttmon-data` создаёт compose; при запуске через `docker run` из п. 2.3 том называется `mqttmon-data`.
Для гарантированно согласованной копии остановите брокер (`docker compose stop broker`) на время архивации.

Восстановление (брокер остановлен, том пуст или будет перезаписан):

```bash
docker compose stop broker
docker run --rm -v mqttmon_mqttmon-data:/data -v "$PWD":/backup alpine \
  sh -c "rm -rf /data/* && tar xzf /backup/mqttmon-backup-2026-12-01.tgz -C /data && chown -R 65532:65532 /data"
docker compose start broker
```

### 5.2. Срок хранения и объём базы

По умолчанию история хранится 30 дней (`MQTTMON_RETENTION_DAYS`), удаление старых записей — каждые 10 минут.
Ориентир по объёму (измерено на 100 000 сообщений формата эмулятора): ≈ 200 байт на сообщение вместе с индексами, т.е. 50 датчиков × 1 сообщение в минуту ≈ 2,2 млн сообщений ≈ 430 МБ в месяц; при отправке раз в 10 с — в 6 раз больше.
Сохранять можно только нужные топики: `MQTTMON_STORE_TOPICS=sensors/#` в `.env` (пустое значение — не сохранять историю).

### 5.3. Обновление

```bash
git pull && docker compose up -d --build
```

База данных совместима между версиями 1.x; схема создаётся автоматически.

## 6. Неполадки

| Симптом | Причина и решение |
|---|---|
| Клиент получает «Connection Refused: not authorised» (код 5) | анонимный вход запрещён — укажите логин и пароль; или эта учётная запись с этого IP временно заблокирована после 10 неудачных попыток (подождите 5 мин) |
| Код 4 «bad user name or password» | неверный пароль; проверьте учётную запись в разделе «Пользователи» |
| Код 2 «identifier rejected» | client ID уже занят сессией *другого* пользователя, длиннее 128 байт, либо пустой при `clean session = 0` |
| Код 3 «server unavailable» | достигнут лимит подключений `MQTTMON_MAX_CONNECTIONS` |
| Код 1 «unacceptable protocol version» | клиент пытается подключиться по MQTT 5.0 — переключите клиент на 3.1.1 |
| Публикации «пропадают» | нет права записи по ACL (сообщение подтверждается, но отбрасывается — см. счётчик «Отказов ACL» на странице «Брокер» и журнал) |
| Подписка вернула код 0x80 | фильтр не разрешён ACL (правило должно покрывать весь фильтр) |
| Соединение рвётся сразу после SUBSCRIBE | фильтр синтаксически неверен (например, `a/#/b` или `a+`) — по спецификации это нарушение протокола |
| Клиент отключается каждые ~1,5 × keep alive | клиент не шлёт PINGREQ — проверьте настройку keep alive |
| Пустые графики | payload не содержит числа (см. п. 3.2) или топик не входит в `MQTTMON_STORE_TOPICS` |
| Панель не открывается с другого компьютера | по умолчанию она опубликована только на 127.0.0.1 — см. п. 2.1 |
| Точка в шапке панели красная (подсказка «Нет связи с брокером») | WebSocket заблокирован прокси; при работе через reverse proxy разрешите `Upgrade` для `/api/ws` |
| После перезапуска контейнера — снова экран входа | сессии панели хранятся в памяти, это ожидаемо |
| Контейнер broker постоянно перезапускается, в журнале `password must be at least 8 characters` | один из паролей в `.env` короче 8 символов |
| Новый `MQTTMON_ADMIN_PASSWORD` не подходит | переменная действует только при первом запуске — используйте прежний пароль или сгенерированный (`/data/initial_admin_password`) |
| `MQTTMON_*` из `.env` не действует | в контейнер передаются только переменные из секции `environment:` в docker-compose.yml — добавьте её туда |
| Пароль `sensors` «сбрасывается» после перезапуска | пользователи из `config/users.json` применяются при каждом старте; меняйте пароль в `.env` |
