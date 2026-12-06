mqttmon - исходный код и запуск в Docker
========================================

Этот архив нужен, если вы хотите менять код или запускать брокер в Docker.
Готовая программа без Docker лежит в архивах mqttmon-<версия>-<система>.zip / .tar.gz.

ЗАПУСК В DOCKER

1. Установите Docker Desktop (Windows/macOS) или Docker Engine (Linux).
2. Распакуйте архив и откройте терминал в его папке.
3. Создайте файл настроек и задайте пароли (не короче 8 символов):
     cp .env.example .env          (Windows: copy .env.example .env)
   В .env заполните MQTTMON_ADMIN_PASSWORD и SENSORS_PASSWORD.
4. Запустите:
     docker compose up -d --build
   С эмулятором датчиков для проверки:
     docker compose --profile demo up -d --build
5. Панель: http://localhost:8080 (логин admin, пароль из .env).
   MQTT: localhost:1883.
6. Остановить: docker compose down (данные сохраняются в томе Docker).
   HTTPS и TLS для MQTT: docker-compose.tls.yml, см. docs/SECURITY.md.

СБОРКА БЕЗ DOCKER

Нужны Go 1.24 и Node.js 20+:
     cd web && npm ci && npm run build && cd ..
     go build -o mqttmon ./cmd/mqttmon
     ./mqttmon
Тесты: go test ./...
Готовые архивы для всех систем: ./scripts/build-release.sh

Подробнее: README.md и папка docs/.
