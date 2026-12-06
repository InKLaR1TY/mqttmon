# Настройка mqttmon

Каждый параметр задаётся переменной окружения `MQTTMON_*` или флагом командной строки (флаг важнее).
Полный список с текущими значениями по умолчанию: `docker run --rm mqttmon:1.0.0 --help`.

## Сеть и TLS

| Переменная | Флаг | По умолчанию | Описание |
|---|---|---|---|
| `MQTTMON_MQTT_ADDR` | `--mqtt-addr` | `:1883` | адрес MQTT по TCP; пустое значение отключает |
| `MQTTMON_MQTTS_ADDR` | `--mqtts-addr` | — | адрес MQTT over TLS, обычно `:8883` |
| `MQTTMON_HTTP_ADDR` | `--http-addr` | `:8080` | адрес панели и API; пустое значение отключает (тогда healthcheck проверяет MQTT-порт). Для healthcheck в образе адрес задавайте переменной, а не флагом |
| `MQTTMON_HTTP_TLS` | `--http-tls` | `false` | отдавать панель по HTTPS (тем же сертификатом) |
| `MQTTMON_TLS_CERT` | `--tls-cert` | — | сертификат сервера (PEM, можно с цепочкой) |
| `MQTTMON_TLS_KEY` | `--tls-key` | — | закрытый ключ (PEM) |
| `MQTTMON_SECURE_COOKIE` | `--secure-cookie` | `false` | ставить у cookie флаг `Secure`, если HTTPS обеспечивает внешний прокси |
| `MQTTMON_TRUST_PROXY` | `--trust-proxy` | `false` | брать IP клиента из `X-Forwarded-For` (только за доверенным прокси!) |

## Учётные записи и доступ

| Переменная | Флаг | По умолчанию | Описание |
|---|---|---|---|
| `MQTTMON_ADMIN_USER` | `--admin-user` | `admin` | имя администратора, создаваемого, если в базе нет ни одного администратора |
| `MQTTMON_ADMIN_PASSWORD` | `--admin-password` | случайный | его пароль (≥ 8 символов). Если задан, применяется к этому пользователю **при каждом запуске** (смена пароля в `.env` + `docker compose up -d`); если пуст — пароль меняется в панели. Если пусто — генерируется и сохраняется только в файл `/data/initial_admin_password` (в журнал не выводится) |
| `MQTTMON_USERS_FILE` | `--users-file` | — | JSON-файл с пользователями, применяется при каждом запуске (см. ниже) |
| `MQTTMON_ALLOW_ANONYMOUS` | `--allow-anonymous` | `false` | разрешить MQTT-подключения без логина |
| `MQTTMON_ANONYMOUS_ACL` | `--anonymous-acl` | `readwrite:#` | права анонимных клиентов: `доступ:шаблон[,доступ:шаблон]`, доступ — `read`, `write`, `readwrite` |
| `MQTTMON_AUTH_MAX_FAILURES` | `--auth-max-failures` | `10` | неудачных входов для пары «IP + имя пользователя» за 5 минут до блокировки этой пары; для IP в целом (по любым именам) порог в 5 раз выше (50). Окно 5 минут фиксировано |
| `MQTTMON_AUTH_BLOCK` | `--auth-block` | `5m` | длительность блокировки (пары или IP) |

## Лимиты брокера

| Переменная | Флаг | По умолчанию | Описание |
|---|---|---|---|
| `MQTTMON_MAX_CONNECTIONS` | `--max-connections` | `10000` | одновременных подключений; сверх лимита — CONNACK 3 «server unavailable» |
| `MQTTMON_MAX_PACKET_SIZE` | `--max-packet-size` | `262144` | максимальный размер пакета, байт; больший пакет закрывает соединение |
| `MQTTMON_MAX_INFLIGHT` | `--max-inflight` | `32` | неподтверждённых сообщений QoS 1 на клиента |
| `MQTTMON_MAX_QUEUED` | `--max-queued` | `1000` | сообщений QoS 1 в очереди сессии (офлайн или окно занято); при переполнении отбрасываются самые старые |
| `MQTTMON_CONNECT_TIMEOUT` | `--connect-timeout` | `10s` | время на отправку CONNECT после TCP-подключения |
| `MQTTMON_SESSION_EXPIRY` | `--session-expiry` | `168h` | удалять офлайн-сессии (clean session = 0) через этот срок; `0` — никогда |
| `MQTTMON_RATE_LIMIT` | `--rate-limit` | `0` | PUBLISH-пакетов в секунду на клиента (0 — без ограничения); лишние не отбрасываются, а замедляются (чтение сокета приостанавливается); допускается кратковременный всплеск до 100 пакетов |
| `MQTTMON_SYS_INTERVAL` | `--sys-interval` | `10s` | период публикации `$SYS/broker/...`; `0` отключает |

Внутренние постоянные: длина client ID — до 128 байт; глубина топика — до 64 уровней;
исходящая очередь соединения — 512 пакетов (сообщения QoS 0 отбрасываются, когда в ней остаётся меньше
`MAX_INFLIGHT + 64` мест; если клиент не успевает принимать и очередь заполнена полностью — соединение закрывается).

## Хранилище

| Переменная | Флаг | По умолчанию | Описание |
|---|---|---|---|
| `MQTTMON_DATA_DIR` | `--data-dir` | `/data` в образе, `./data` вне его | каталог базы `mqttmon.db` |
| `MQTTMON_RETENTION_DAYS` | `--retention-days` | `30` | срок хранения истории; `0` — бессрочно |
| `MQTTMON_STORE_TOPICS` | `--store-topics` | `#` | фильтры сохраняемых топиков через запятую; пусто — история не пишется (топики `$SYS` не сохраняются никогда) |
| `MQTTMON_STORE_MAX_PAYLOAD` | `--store-max-payload` | `4096` | сколько байт payload сохранять в истории |

## Журнал

| Переменная | Флаг | По умолчанию | Описание |
|---|---|---|---|
| `MQTTMON_LOG_LEVEL` | `--log-level` | `info` | `debug`, `info`, `warn`, `error` |
| `MQTTMON_LOG_FORMAT` | `--log-format` | `text` | `text` или `json` (для систем сбора журналов) |

## Переменные docker-compose.yml

Читаются из `.env` (шаблон — `.env.example`). В контейнер брокера попадают только переменные, перечисленные в
секции `environment:` сервиса `broker` в `docker-compose.yml`; **прочие `MQTTMON_*` из этого документа добавьте
туда же**, одной записи в `.env` недостаточно. `MQTTMON_PANEL_BIND` используется только в `ports`, `EMU_*` — в
контейнере эмулятора.

| Переменная | Описание |
|---|---|
| `SENSORS_PASSWORD` | **обязательна**: пароль учётной записи `sensors` (роль device, `sensors/#`) для датчиков и эмулятора |
| `MQTTMON_ADMIN_PASSWORD` | пароль администратора (иначе генерируется) |
| `VIEWER_PASSWORD` | пароль учётной записи `dashboard` (роль viewer); пусто — не создаётся |
| `MQTTMON_PANEL_BIND` | интерфейс, на котором публикуется панель (по умолчанию `127.0.0.1`) |
| `MQTTMON_RETENTION_DAYS`, `MQTTMON_STORE_TOPICS`, `MQTTMON_LOG_LEVEL`, `MQTTMON_SECURE_COOKIE`, `MQTTMON_TRUST_PROXY` | см. выше |
| `EMU_INTERVAL`, `EMU_DEVICES` | период публикации и число устройств эмулятора |

## Файл пользователей

`MQTTMON_USERS_FILE` указывает на JSON-файл. При каждом запуске перечисленные в нём пользователи создаются
или обновляются (пароль, роль и ACL берутся из файла); остальные учётные записи в базе не затрагиваются.

```json
{
  "users": [
    {
      "username": "greenhouse-1",
      "password": "${GREENHOUSE_PASSWORD}",
      "role": "device",
      "acl": [
        { "pattern": "sensors/%u/#", "access": "readwrite" },
        { "pattern": "commands/#", "access": "read" }
      ]
    },
    {
      "username": "grafana",
      "password_hash": "$2a$10$...",
      "role": "viewer",
      "acl": [{ "pattern": "sensors/#", "access": "read" }]
    }
  ]
}
```

* В примере `greenhouse-1` может писать только в `sensors/greenhouse-1/#` (`%u` — имя пользователя). Поставляемый
  `config/users.json` проще: учётная запись `sensors` пишет во всю ветку `sensors/#`. Переменные, на которые ссылается
  файл (`${...}`), должны быть переданы в контейнер (секция `environment:`).
* `password` — пароль открытым текстом; ссылки `${ИМЯ}` подставляются из переменных окружения, поэтому секреты
  можно не хранить в файле. Если пароль после подстановки пуст, пользователь пропускается с предупреждением.
* `password_hash` — готовый bcrypt-хеш: `docker run --rm -i mqttmon:1.0.0 hash-password` (пароль читается из stdin).
* `role` — `admin`, `viewer` или `device`; `acl` — список правил (для `admin` не нужен).

## Служебные команды

| Команда | Назначение |
|---|---|
| `mqttmon` или `mqttmon serve` | запуск брокера |
| `mqttmon version` | версия |
| `mqttmon hash-password` | bcrypt-хеш пароля из stdin |
| `mqttmon healthcheck` | проверка `/healthz` (используется `HEALTHCHECK` в образе) |
