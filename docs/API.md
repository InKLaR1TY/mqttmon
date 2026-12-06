# API mqttmon

Базовый адрес — адрес панели (`http://localhost:8080`). Все ответы — JSON; ошибки: `{"error": "текст"}` с кодом 4xx/5xx.

## Аутентификация

Сессионная cookie `mqttmon_session` выдаётся при входе. Все **изменяющие** запросы (POST/PUT/DELETE) должны содержать
заголовок `X-Requested-With: mqttmon` (защита от CSRF); если передан заголовок `Origin`, он должен совпадать с `Host`.

```bash
# вход (cookie сохраняется в файл jar)
curl -c jar -H 'X-Requested-With: mqttmon' -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"..."}' http://localhost:8080/api/auth/login
# запрос с сессией
curl -b jar http://localhost:8080/api/stats
```

| Код | Значение |
|---|---|
| 400 | ошибка проверки данных (неверный JSON, слабый пароль, неверный шаблон ACL, недопустимый топик) |
| 401 | нет сессии или она истекла; неверные имя или пароль при входе |
| 403 | недостаточно прав (нужна роль admin), вход учётной записью `device`, топик вне ACL наблюдателя, или запрос отклонён CSRF-защитой |
| 404 | клиент не подключён, retained-сообщения нет |
| 409 | сессия не найдена или клиент подключён (`DELETE /api/sessions/{id}`) |
| 429 | пара «IP + имя» или IP временно заблокированы после неудачных входов |

## Методы

| Метод и путь | Роль | Описание |
|---|---|---|
| `GET /healthz` | — | `{"status":"ok"}`; для проверок готовности |
| `POST /api/auth/login` | — | тело `{"username","password"}` → `{"username","role"}` и cookie |
| `POST /api/auth/logout` | — | завершает сессию |
| `GET /api/auth/me` | viewer | `{"username","role","version"}` |
| `GET /api/stats` | viewer | `{"broker": {...}, "storage": {...}}` — см. ниже |
| `GET /api/clients` | viewer | список сессий: `client_id`, `username`, `connected`, `remote_addr`, `protocol`, `tls`, `keep_alive`, `clean_session`, `connected_at` / `disconnected_at`, `subscriptions[{filter,qos}]`, `inflight`, `queued`, `messages_in`, `messages_out`, `has_will` |
| `DELETE /api/clients/{id}` | admin | отключить клиента (его Last Will будет опубликовано; 404, если клиент не подключён) |
| `DELETE /api/sessions/{id}` | admin | удалить офлайн-сессию (409, если сессии нет или клиент подключён) |
| `GET /api/topics` | viewer | топики из истории (наблюдателю — только разрешённые его ACL на чтение): `topic`, `first_ts`, `last_ts` (мс), `count`, `last_payload`, `last_value`, `unit`, `last_client`, `retained` |
| `GET /api/history?topic=&from=&to=&points=` | viewer | агрегированная история числовых значений; `from`/`to` — мс Unix или RFC 3339 (по умолчанию последний час), `points` — число интервалов (1…5000, по умолчанию 500). Ответ: `{"topic","from","to","bucket_ms","points":[{"t","avg","min","max","count"}]}`, `t` — начало интервала. Для наблюдателя вне его ACL — 403 |
| `GET /api/messages?topic=&limit=&before=` | viewer | последние сообщения топика (новые первыми; `limit` ≤ 1000): `t`, `payload`, `value`, `qos`, `retain`, `client_id`. Для наблюдателя вне его ACL — 403 |
| `DELETE /api/topics?topic=` | admin | удалить историю и статистику топика |
| `DELETE /api/retained?topic=` | admin | удалить retained-сообщение (404, если его нет) |
| `POST /api/publish` | admin | `{"topic","payload","qos","retain"}` — опубликовать сообщение (как от клиента `$panel`) |
| `GET /api/users` | admin | пользователи: `username`, `role`, `acl[{pattern,access}]`, `created_at` (без хешей паролей) |
| `PUT /api/users/{name}` | admin | создать или изменить: `{"password"?, "role", "acl"}`; пустой пароль при изменении — оставить прежний. Ответ содержит `disconnected` — сколько MQTT-подключений пользователя разорвано |
| `DELETE /api/users/{name}` | admin | удалить пользователя (последнего администратора удалить нельзя) |
| `GET /api/ws` | viewer | WebSocket с живыми данными |
| `GET /api/ws?stream=<шаблон>` | viewer | WebSocket-поток всех сообщений под шаблон (для «Монитора») |
| `GET /api/connection-info` | viewer | `lan_ips` (IPv4 компьютера в локальной сети), `public_host` (`MQTTMON_PUBLIC_HOST`), `hostname`, `mqtt_port`, `mqtts_port`, `anonymous`, `in_docker` |
| `GET /api/devices` | viewer | профили устройств (наблюдателю — только с топиками из его ACL) |
| `POST /api/devices` | admin | создать профиль (409, если `id` занят) |
| `GET /api/devices/{id}` | viewer | профиль |
| `PUT /api/devices/{id}` | admin | изменить профиль (создаёт, если его нет) |
| `DELETE /api/devices/{id}?history=1` | admin | удалить профиль; с `history=1` — и историю, и retained-сообщения всех топиков устройства. Ответ: `topics_deleted` |
| `GET /api/devices/{id}/data` | viewer | последние значения метрик: `metrics[{source,topic,label,unit,kind,value,payload,last_ts,count}]`, `last_ts` |
| `GET /api/discover?filter=&since=` | admin | топики, приходившие после `since` (мс, по умолчанию 15 мин назад) под шаблон `filter` (по умолчанию `#`): `topic`, `last_ts`, `count`, `payload`, `value`, `unit`, `kind` (`number`/`binary`/`text`/`json`), `fields[{path,topic,value,unit,kind}]`, `client`, `retained`, `claimed_by` (id устройства, которому топик уже принадлежит) |
| `GET /api/settings` | admin | `{"anonymous": {"enabled","acl","locked","default_acl"}}` |
| `PUT /api/settings/anonymous` | admin | `{"enabled", "acl"?}` — подключение без пароля; применяется сразу, при выключении анонимные клиенты отключаются. 409, если режим задан `MQTTMON_ALLOW_ANONYMOUS=true` или флагом |
| `GET /api/rules` | viewer | правила с состоянием: поля правила + `active`, `keys[{key,active,value,unit,last_ts,since}]` |
| `POST /api/rules` | admin | `{"name","device","source","op","threshold","minutes","publish","enabled"}`; `op`: `gt`, `lt`, `ge`, `le`, `eq`, `ne`, `nodata` (для `nodata` — `minutes`) |
| `PUT /api/rules/{id}`, `DELETE /api/rules/{id}` | admin | изменить / удалить правило |
| `GET /api/events?kind=&level=&q=&limit=&offset=&since_id=` | viewer | журнал событий, новые первыми: `{"items":[{id,ts,kind,level,source,message,data}],"total","active_alerts"}`; `kind` — список через запятую |
| `GET /api/history.csv?topic=&from=&to=&excel=1` | viewer | сырые значения за период в CSV (`timestamp_ms,time,topic,value,payload,client_id`, до 200 000 строк); `excel=1` — разделитель `;`, десятичная запятая и BOM |

### Поля JSON и производные топики

Если payload — JSON-объект без поля `value`/`val`/`v`, брокер извлекает все числовые и логические поля
(вложенность до 4 уровней, не более 32 полей) и хранит каждое как отдельный ряд истории под именем
`<топик>#<путь>`: например `tele/kitchen/SENSOR#AM2301.Temperature` или `zigbee2mqtt/living#humidity`.
Такие «производные топики» есть в `/api/topics` (поля `source` и `field`), с ними работают
`/api/history`, `/api/messages`, `/api/history.csv`, правила и профили устройств. Символ `#` в имени MQTT-топика
недопустим, поэтому конфликтов с реальными топиками нет. Удаление топика удаляет и его поля.
Единица определяется по полю `unit`/`units`/`u`, иначе по имени (temperature → °C, humidity → %, pressure → гПа,
co2 → ppm, battery → %, power → Вт, voltage → В, current → А, energy → кВт·ч, illuminance/lux → лк, linkquality → LQI).

### Профиль устройства

```json
{"id": "kitchen", "name": "Кухня", "kind": "tasmota",
 "topics": ["tele/kitchen/#", "stat/kitchen/#"],
 "command_topic": "cmnd/kitchen",
 "metrics": [
   {"source": "tele/kitchen/SENSOR#AM2301.Temperature", "label": "Температура", "unit": "°C", "digits": 1, "min": 0, "max": 40},
   {"source": "tele/kitchen/STATE#POWER", "label": "Реле", "kind": "binary", "on_label": "вкл", "off_label": "выкл"}
 ]}
```

`source` — топик, топик#поле или шаблон с `+`/`#`. Если `metrics` пуст, показываются все показания топиков устройства.
Топики `sensors/<имя>/<метрика>` без профиля по-прежнему автоматически считаются устройством `<имя>`.

### Статистика (`GET /api/stats`)

`broker`: `version`, `started_at`, `uptime_seconds`, `clients_connected`, `clients_peak`, `sessions_total`,
`connections_total`, `subscriptions`, `retained`, `messages_received`, `messages_sent`, `messages_dropped`,
`bytes_received`, `bytes_sent`, `auth_failures`, `acl_denied`, `protocol_errors`, `rate_in`, `rate_out`
(сообщений/с, среднее за 5 с), `heap_alloc`, `mem_sys`, `goroutines`, `max_connections`.

`storage`: `path`, `size_bytes` (база + WAL), `messages` (число записей, кэш 10 с), `written`, `dropped`,
`queue_len`, `retention_hours`, `store_filter`.

## WebSocket `/api/ws`

Сервер только отправляет сообщения (клиент ничего не шлёт). Соединение требует сессионной cookie и
`Origin`, совпадающего с адресом панели.

```json
{"type": "stats", "data": {"broker": {...}, "storage": {...}}}
```
— при подключении и далее каждые 2 с.

```json
{"type": "messages", "data": [
  {"topic": "sensors/kitchen/temperature", "payload": "{\"value\": 22.4, \"unit\": \"°C\"}",
   "value": 22.4, "unit": "°C", "t": 1767225600123, "qos": 0, "retain": false,
   "client_id": "emu-kitchen", "count": 1}
]}
```
— каждые 0,5 с, если были сообщения (наблюдателю — только топики из его ACL): по каждому изменившемуся топику последнее сообщение и `count` — сколько
сообщений пришло за интервал (так панель не перегружается при тысячах сообщений в секунду). Топики `$SYS` не передаются.

```json
{"type": "clients_changed"}
```
— клиент подключился или отключился (повод обновить список клиентов).

Для JSON с несколькими полями в `messages` дополнительно приходят записи производных топиков
(`topic` = `<топик>#<поле>`, `source`, `field`, `kind`).

```json
{"type": "event", "data": {"id": 42, "ts": 1767225600123, "kind": "rule_fired", "level": "alert", "source": "kitchen", "message": "..."}}
```
— новое событие журнала (`kind`: `client_connected`, `client_disconnected`, `rule_fired`, `rule_cleared`, `login`, `login_failed`,
`device_created`, `device_deleted`, `settings`).

С параметром `?stream=<шаблон>` соединение работает в режиме потока: каждые 0,25 с приходит
`{"type":"stream","data":[{topic,payload,size,value,unit,fields,t,qos,retain,client_id}],"dropped":N}` со всеми
сообщениями под шаблон (до 400 за интервал, остальные считаются в `dropped`).

Оповещения правил с флагом `publish` публикуются брокером в `alerts/<устройство>` (или `alerts/rule-<id>`):
`{"rule_id","rule","state":"fired"|"cleared","source","value","op","threshold","minutes","ts"}`.

## Топики `$SYS`

Публикуются брокером каждые `MQTTMON_SYS_INTERVAL` (10 с) как retained; подписаться может администратор
или пользователь с правилом `read` на `$SYS/#`:

`$SYS/broker/version`, `uptime`, `clients/connected`, `clients/total`, `clients/maximum`, `messages/received`,
`messages/sent`, `messages/dropped`, `load/messages/received/1sec`, `load/messages/sent/1sec`, `bytes/received`,
`bytes/sent`, `subscriptions/count`, `retained messages/count`, `heap/current`.
