# Go Task Service

Учебный проект на Go: сервис задач, который разбирает URL на схему, host, путь и сегменты пути.

- **Checkpoint 1:** создание, валидация, хранение и синхронная обработка задач.
- **Checkpoint 2:** конкурентная обработка задач через пул воркеров с ограниченной очередью.
- **Checkpoint 3:** HTTP API поверх сервиса и пула, таймаут и отмена остановки, graceful shutdown.

## Запуск

Нужен Go `1.27.1` или совместимая версия.

```bash
git clone https://github.com/crapxxi/go.git
cd go

go run ./cmd/server # сервер на :8080 (3 воркера, очередь на 10 задач)

gofmt -l .          # должно быть пусто
go vet ./...
go test ./...
go test -race ./...
```

## Структура

| Файл | Назначение |
| --- | --- |
| `task.go` | Модель задачи, статусы, ошибки |
| `url_parser.go`, `default_url_parser_impl.go` | Интерфейс и реализация разбора URL |
| `task_service.go`, `task_service_impl.go` | Хранилище задач, создание, получение, обработка, переходы статусов |
| `worker_pool.go` | Пул воркеров и очередь задач |
| `http_handler.go` | HTTP API: `POST /tasks`, `GET /tasks/{id}` |
| `shutdown.go` | `ShutdownContext`: остановка пула с ограничением по времени |
| `cmd/server/main.go` | Запуск сервера и graceful shutdown |
| `*_test.go` | Тесты |

## Использование

```go
service := NewTaskService(&DefaultURLParser{})

pool, err := NewWorkerPool(service, 3, 10) // 3 воркера, очередь на 10 задач
if err != nil { /* ... */ }

task, err := service.CreateTask(URLInput{RawURL: "https://example.com/api/users"})
// task.Status == PENDING; некорректный URL возвращает ErrInvaidInput

err = pool.Submit(task.ID) // возвращается сразу, не дожидаясь обработки
// ErrQueueFull, ErrPoolStopped, ErrInvalidTransition, ErrTaskAlreadyHandled, ErrTaskNotFound

pool.Shutdown() // дожидается обработки всех принятых задач

done, _ := service.GetTask(task.ID)
// done.Status == COMPLETED, done.Result.Segments == [api users]
```

Синхронный `ProcessTask(id)` из Checkpoint 1 тоже сохранён.

## Архитектура

```text
CreateTask ──> TaskService (map + RWMutex)
                    ^
Submit(id) ──> queue: chan string (буфер N)
                    |
          +---------+---------+
          v         v         v
      worker 1  worker 2  worker 3   ── process(id) ──> TaskService
```

- **Воркеры.** При создании пула запускается фиксированное число горутин (`workers`). Каждая читает ID задач из канала в цикле `for id := range queue` и обрабатывает задачи одну за другой. Число воркеров задаётся параметром, в примере и тестах используется 2–4.
- **Очередь.** Буферизированный канал `chan string` ёмкостью `queueSize`, в примере 10. Канал хранит ID задач, а сами задачи остаются в `TaskService`.
- **Полная очередь.** Задача **отклоняется**: `Submit` делает неблокирующую отправку (`select` с `default`) и возвращает `ErrQueueFull`. Статус задачи откатывается обратно в `PENDING`, поэтому её можно отправить позже.

## Жизненный цикл задачи

```text
PENDING ──Submit──> QUEUED ──worker──> PROCESSING ──> COMPLETED
   ^                  |                     └───────> FAILED
   └── очередь полна ─┘
PENDING ──ProcessTask (синхронно)──> PROCESSING ──> COMPLETED / FAILED
```

- `Submit` принимает только задачи в статусе `PENDING`.
- Повторная отправка задачи в статусе `QUEUED` или `PROCESSING` возвращает `ErrInvalidTransition`.
- Задачу в статусе `COMPLETED` или `FAILED` обработать повторно нельзя: возвращается `ErrTaskAlreadyHandled`.
- Каждый переход статуса выполняется методом `transition`: проверка текущего статуса и его смена происходят под одной блокировкой. Поэтому одну задачу не могут взять два воркера или два вызова `Submit`.

## Синхронизация

- **`TaskService.mu` (`sync.RWMutex`)** защищает map `tasks`, счётчик `nextId` и **поля всех задач** внутри map. Чтение (`GetTask`) идёт под `RLock`, запись под `Lock`.
- **Наружу отдаются только копии задач** (`clone`). Иначе вызывающий код читал бы поля задачи без блокировки, пока воркер их меняет, и получилась бы гонка данных.
- **Lock не удерживается во время разбора URL.** Схема такая: блокировка → `PROCESSING` → разблокировка → `Parse` → блокировка → запись результата. Пока одна задача обрабатывается, остальные можно читать и обновлять.
- **`WorkerPool.mu` (`sync.RWMutex`)** защищает флаг `stopped`. `Submit` держит `RLock`, пока проверяет флаг и отправляет в канал, а `Shutdown` берёт `Lock`, чтобы закрыть канал. Поэтому отправка в закрытый к
## HTTP API (Checkpoint 3)

### POST /tasks

Принимает URL, создаёт задачу и ставит её в очередь пула. Задача обрабатывается позже, в воркере.

```bash
curl -i -X POST localhost:8080/tasks -d '{"url":"https://example.com/api/users"}'
```

```text
HTTP/1.1 202 Accepted
{"id":"task-1","status":"queued"}
```

| Код | Когда |
| --- | --- |
| `202` | задача принята и поставлена в очередь |
| `400` | некорректный JSON или невалидный URL |
| `405` | метод не `POST` |
| `503` | очередь полна или пул остановлен |

### GET /tasks/{id}

Возвращает текущее состояние задачи и результат, если он уже есть.

```bash
curl localhost:8080/tasks/task-1
```

```text
{"id":"task-1","status":"COMPLETED","result":{"Scheme":"https","Host":"example.com","FullPath":"/api/users","Segments":["api","users"],"SegmentCount":2}}
```

| Код | Когда |
| --- | --- |
| `200` | задача найдена |
| `404` | задачи с таким ID нет |
| `405` | метод не `GET` |

### Как HTTP работает с пулом воркеров

1. Хендлер `POST /tasks` разбирает JSON и вызывает `CreateTask`: задача создаётся со статусом `PENDING`.
2. `pool.Submit(id)` кладёт ID в очередь и сразу возвращается. Хендлер отвечает `202`, не дожидаясь обработки.
3. Воркер берёт ID из очереди и обрабатывает задачу. Клиент узнаёт результат через `GET /tasks/{id}`.
4. Если очередь полна (`ErrQueueFull`) или пул остановлен (`ErrPoolStopped`), хендлер отвечает `503`.

## Контексты и таймауты

- Контекст HTTP-запроса (`r.Context()`) **не передаётся** в пул и в обработку задачи. Поэтому принятая задача не отменяется, когда клиент закрыл соединение или запрос завершился.
- Остановка ограничена по времени: в `main.go` создаётся `context.WithTimeout` на 10 секунд, и он передаётся в `srv.Shutdown` и в `pool.ShutdownContext`.
- `ShutdownContext(ctx)` ждёт завершения воркеров, но не дольше, чем позволяет `ctx`. Если контекст отменён или время вышло, возвращается `context.Canceled` или `context.DeadlineExceeded`, и приложение не зависает.
- Сигналы `Ctrl+C` и `SIGTERM` ловятся через `signal.NotifyContext`.

## Graceful shutdown

При получении сигнала `main` делает по порядку:

1. `srv.Shutdown(ctx)`: сервер перестаёт принимать новые соединения, текущие запросы дорабатывают.
2. `pool.ShutdownContext(ctx)`: пул перестаёт принимать задачи (новый `Submit` возвращает `ErrPoolStopped`, HTTP отвечает `503`), канал закрывается, воркеры дорабатывают уже принятые задачи и завершаются.
3. Если за 10 секунд не уложились, остановка прекращается с сообщением в лог.

HTTP останавливается раньше пула, поэтому в закрытый канал никто не пишет.

## Тесты

```bash
go test ./...
go test -race ./...
```

- `http_handler_test.go`: создание задачи, битый JSON, невалидный URL, получение задачи, несуществующая задача, неверный метод, полная очередь, отправка после остановки, конкурентные запросы.
- `shutdown_test.go`: отмена контекста, таймаут, завершение принятых задач и отказ в приёме после остановки.
- Тесты не используют `time.Sleep` для синхронизации: ожидание построено на каналах и `Shutdown`.
