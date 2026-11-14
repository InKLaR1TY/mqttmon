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

## Топики `$SYS`

Публикуются брокером каждые `MQTTMON_SYS_INTERVAL` (10 с) как retained; подписаться может администратор
или пользователь с правилом `read` на `$SYS/#`:

`$SYS/broker/version`, `uptime`, `clients/connected`, `clients/total`, `clients/maximum`, `messages/received`,
`messages/sent`, `messages/dropped`, `load/messages/received/1sec`, `load/messages/sent/1sec`, `bytes/received`,
`bytes/sent`, `subscriptions/count`, `retained messages/count`, `heap/current`.
