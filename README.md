# Go Task Service

Учебный проект на Go: сервис задач, который разбирает URL на схему, host, путь и сегменты пути.

- **Checkpoint 1:** создание, валидация, хранение и синхронная обработка задач.
- **Checkpoint 2:** конкурентная обработка задач через пул воркеров с ограниченной очередью.

## Запуск

Нужен Go `1.27.1` или совместимая версия. Отдельного `main.go` нет: это библиотека, и её работа проверяется тестами.

```bash
git clone https://github.com/crapxxi/go.git
cd go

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