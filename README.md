# Backend README

## Основной сценарий для пользователя

1. Пользователь регистрируется и создаёт бренд
2. Для бренда задаются ключевые слова и выбираются источники
3. Backend подтягивает сообщения из этих источников
4. Сообщения привязываются к бренду по ключевым словам
5. Дальше запускается пересчёт тем
6. Фронт получает список тем, график по сообщениям и уведомления по настройке алерта бренда

## Архитектура общая

Система состоит из 5 основных частей:

- HTTP API на `Gin` принимает запросы от фронта или Swagger
- `handlers` реализует бизнес-логику по брендам, темам, источникам и пользователям
- `sourcecron` по расписанию ходит во внешние источники и сохраняет новые сообщения
- `db` хранит модель данных, синхронизацию бренда с сообщениями и очередь ML задач
- внешний ML сервис получает сообщения бренда и возвращает темы + score

### Как части взаимодействуют

- Точка входа приложения: `cmd/api/main.go`
- Роутинг и middleware: `internal/server/server.go`
- Конфиг и env: `internal/config/config.go`
- Работа с БД и модели: `internal/db/*`
- Парсинг источников: `pkg/sourceparser/*`
- Планировщик фоновых задач: `internal/sourcecron/scheduler.go`
- Логика тем и ML-пайплайн: `internal/handlers/topics.go`

## Запуск

### Что нужно

- Go `1.25`
- PostgreSQL `17`
- внешний ML-сервис доступный по `ML_SERVER_ADDRESS`

### Локальный запуск

1. Скопировать env:

```bash
cp .env.example .env
```

2. Заполнить `.env`, например так:

```env
DB_HOST=localhost
DB_PORT=5432
DB_USER=postgres
DB_PASSWORD=postgres
DB_NAME=prod

ENVIRONMENT=dev

SERVER_ADDR=:8080
JWT_SECRET_KEY=dev-secret
JWT_EXPIRATION=86400
JWT_COOKIE_SECURE=false

ALLOWED_ORIGINS=http://localhost:3000

ML_SERVER_ADDRESS=http://localhost:8081
```

3. Поднять Postgres и API:

```bash
docker compose up --build
```

4. Либо запустить API отдельно:

```bash
go run ./cmd/api
```

После старта полезные ссылки:

- Swagger UI: `http://localhost:8080/swagger/index.html`
- Health: `http://localhost:8080/v1/healthz`
- Metrics: `http://localhost:8080/metrics`
- OpenAPI файлы также лежат в `docs/swagger.yaml` и `docs/swagger.json`

## Модель данных

- `User` - пользователь системы
- `Brand` - бренд пользователя. У бренда есть имя, логотип, список выбранных источников, настройки алерта и служебные поля для состояния топиков
- `Keyword` - ключевые слова бренда. По ним сообщения привязываются к бренду
- `Message` - сохранённое сообщение из внешнего источника
- `BrandMessage` - связь между брендом и сообщением. Тут же хранится risk score сообщения
- `Topic` - топик, найденный ML сервисом для бренда
- `TopicMessage` - связь между темой и сообщением
- `MLJob` - задача на пересчёт тем которая работает для внутренней очереди

Источники захардкожены в `internal/config/source_catalog.json` а выбранные ключи хранятся прямо в `Brand.SourceKeys`

### Настройки алерта бренда

- В API они передаются и возвращаются вложенным объектом `alerts`
- `alerts.threshold` - порог количества сообщений за текущий час
- `alerts.enabled` - включает или выключает отправку уведомления
- `alerts.last_notified_period_start` - начало последнего часового окна по которому уже отправляли уведомление

## Переходы состояний

### Состояние тем у бренда

- `topics_dirty = true` значит, что темы надо пересчитать
- `topics_refreshing = true` значит, что пайплайн сейчас выполняется и фронт должен показывать loading индикатор
- `topics_coverage_from/to` хранит окно по которому темы уже актуальны
- `topics_dirty_from/to` хранит окно которое надо пересчитать

### Состояние ML задачи во внутренней очереди

- `queued`
- `in_progress`
- `success`
- `failed`
- `canceled`

## Авторизация

- при `signup` и `login` backend создаёт JWT
- JWT кладётся в `HttpOnly` куки `authorization`
- дальше middleware достаёт пользователя по email из токена
