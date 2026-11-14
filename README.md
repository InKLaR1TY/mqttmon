# mqttmon — лёгкий MQTT-брокер со встроенной панелью мониторинга датчиков

[![ci](https://github.com/InKLaR1TY/mqttmon/actions/workflows/ci.yml/badge.svg)](https://github.com/InKLaR1TY/mqttmon/actions/workflows/ci.yml)
![Go](https://img.shields.io/badge/Go-1.24-00ADD8?logo=go&logoColor=white)
![React](https://img.shields.io/badge/React-18-61DAFB?logo=react&logoColor=black)
[![License: MIT](https://img.shields.io/badge/license-MIT-green)](LICENSE)

Lightweight MQTT 3.1.1 broker in Go with a built-in SQLite history and a React dashboard, in one Docker container.

`mqttmon` заменяет связку «брокер + база данных + Grafana/Node-RED» одним контейнером:
MQTT-брокер, хранилище истории показаний и веб-панель запускаются одной командой.

![Схема](docs/img/architecture.svg)

## Возможности

- брокер MQTT 3.1.1 на Go без сторонних MQTT-библиотек: QoS 0/1, шаблоны `+` и `#`, retained, Last Will, постоянные сессии, `$SYS`;
- пользователи с ролями и правами на топики, защита от подбора паролей, TLS;
- история показаний в SQLite с графиками за 15 минут … 30 дней;
- веб-панель на React: датчики в реальном времени, клиенты, топики, управление пользователями;
- эмулятор датчиков на Python для демонстрации и нагрузки.

## Быстрый старт

Нужен только Docker (Docker Desktop на Windows/macOS или Docker Engine на Linux).

```bash
git clone https://github.com/InKLaR1TY/mqttmon.git && cd mqttmon
cp .env.example .env          # задайте SENSORS_PASSWORD (обязательно) и MQTTMON_ADMIN_PASSWORD, не короче 8 символов
docker compose --profile demo up -d --build
```

* Панель: <http://localhost:8080> — пользователь `admin`, пароль из `MQTTMON_ADMIN_PASSWORD` в `.env`
  (если оставить пустым, пароль сгенерируется: `docker compose cp broker:/data/initial_admin_password ./admin-password.txt`).
  По HTTP панель доступна только с этого компьютера; для доступа из сети — HTTPS, см. [SECURITY.md](docs/SECURITY.md).
  `MQTTMON_ADMIN_PASSWORD` применяется только при первом запуске; позже пароль меняется в панели.
* MQTT: `localhost:1883`. Эмулятор (`--profile demo`) сразу начинает публиковать показания 7 устройств.
* Без эмулятора: `docker compose up -d`.
* Сценарии нештатных ситуаций без физических датчиков: `docker compose run --rm scenarios list`, см. [PLAYGROUND.md](docs/PLAYGROUND.md).

Запуск одного контейнера без compose (образ сначала собирается):

```bash
docker build -t mqttmon:1.0.0 .
docker run -d --name mqttmon -p 1883:1883 -p 8080:8080 -v mqttmon-data:/data -e MQTTMON_ADMIN_PASSWORD=СвойПароль123 mqttmon:1.0.0
```

Подключение датчика (пример с `mosquitto_pub`):

```bash
mosquitto_pub -h localhost -u sensors -P <SENSORS_PASSWORD> -t sensors/kitchen/temperature -m '{"value": 22.4, "unit": "°C"}'
```

## Производительность

Сравнивал с Eclipse Mosquitto 2.0.20 в одинаковых контейнерах (2 CPU, 1 ГБ). Кратко:

| | Mosquitto | mqttmon |
|---|---|---|
| 5 000 одновременных подключений | держит, 26 МиБ | держит, 82 МиБ |
| Рассылка на 1 000 подписчиков, p50 задержки | 2,7 с | 5 мс |

mqttmon лучше масштабируется по ядрам, но расходует больше памяти. Методика и все сценарии — в [BENCHMARK.md](docs/BENCHMARK.md).

## Стек

Go 1.24 (стандартная библиотека `net`, без MQTT-библиотек) · SQLite (`modernc.org/sqlite`, без CGO) · React 18 +
TypeScript + Vite + Chart.js · Python 3 + paho-mqtt · Docker (distroless, non-root) · GitHub Actions · pytest.

## Известные ограничения и TODO

* MQTT 5.0 и MQTT поверх WebSocket не поддерживаются; подписчикам сообщения доставляются максимум с QoS 1.
* Один узел, без кластеризации; сессии панели хранятся в памяти.
* В планах: MQTT 5.0 (reason codes, session expiry), MQTT over WebSocket, экспорт метрик в Prometheus.

## Документация

| Документ | Содержание |
|---|---|
| [Руководство пользователя](docs/USER_GUIDE.md) | установка, подключение датчиков (Python, ESP32/Arduino, CLI), работа с панелью, резервное копирование, неполадки |
| [Проверка без датчиков](docs/PLAYGROUND.md) | эмулятор и сценарии: протечка, обрыв связи, перегрев, мусор в данных, атака, нагрузка |
| [Настройка](docs/CONFIGURATION.md) | все параметры (переменные окружения и флаги), файл пользователей |
| [Безопасность](docs/SECURITY.md) | модель угроз, механизмы защиты, включение TLS, рекомендации для эксплуатации |
| [Архитектура](docs/ARCHITECTURE.md) | компоненты, потоки данных, сессии и QoS, хранилище, соответствие MQTT 3.1.1 |
| [API](docs/API.md) | REST и WebSocket |
| [Тестирование](docs/TESTING.md) | как запускать тесты и что они проверяют |
| [Сравнение с Mosquitto](docs/BENCHMARK.md) | методика и результаты нагрузочного тестирования |
| [Обзор MQTT и брокеров](docs/ANALYSIS.md) | протокол, отличия 5.0 от 3.1.1, сравнение Mosquitto / EMQX / HiveMQ CE |

## Структура репозитория

```
cmd/mqttmon/        точка входа брокера (конфигурация, запуск)
cmd/mqttbench/      инструмент нагрузочного тестирования
internal/packets/   кодирование/декодирование пакетов MQTT 3.1.1
internal/topics/    проверка и сопоставление топиков, дерево подписок
internal/broker/    ядро: подключения, сессии, маршрутизация, QoS, retain, Last Will, $SYS
internal/auth/      пользователи, роли, ACL, защита от подбора
internal/storage/   SQLite: история, топики, retained, пользователи
internal/api/       REST/WebSocket API и раздача панели
internal/mqttclient/ минимальный MQTT-клиент для тестов и бенчмарка
web/                веб-панель (React + TypeScript, Vite)
emulator/           эмулятор датчиков (Python, paho-mqtt)
tests/functional/   функциональные тесты (pytest + paho-mqtt)
bench/              сценарий сравнения с Mosquitto и результаты
deploy/             генерация сертификатов TLS
config/             файл пользователей для docker compose
```

## Автор и лицензия

Автор — [InKLaR1TY](https://github.com/InKLaR1TY). Лицензия MIT, см. [LICENSE](LICENSE).
