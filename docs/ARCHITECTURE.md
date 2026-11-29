# Архитектура

Документ отвечает на вопросы, которые задают на защите: как разделены слои, как
устроена модель данных, где живёт конкурентность, как проверяются права доступа.

## Слои и зависимости

```mermaid
flowchart TD
    CLI["internal/cli<br/>cobra, вывод, флаги"]
    SVC["internal/service<br/>сценарии, проверка прав"]
    DOM["internal/domain<br/>сущности, статусы, ошибки"]
    PG["internal/storage/postgres<br/>SQL, транзакции, миграции, claim"]
    CLI2["internal/client/speech<br/>SpeechClient + mock + whisper"]
    CLI3["internal/client/llm<br/>LLMClient + mock + llamacpp"]
    TR["internal/client/transport<br/>HTTP, ошибки, лимиты"]
    WK["internal/worker<br/>диспетчер, пул, обработка"]
    ASR[("speaches / faster-whisper<br/>:8000/v1")]
    LLMSRV[("llama-server + GGUF<br/>:8080/v1")]

    CLI --> SVC
    SVC --> DOM
    SVC -.->|порты| PG
    WK --> DOM
    WK -.->|QueueStore + Store| PG
    WK --> CLI2
    WK --> CLI3
    CLI2 -.->|HTTP| TR
    CLI3 -.->|HTTP| TR
    CLI2 -->|"/v1/audio/transcriptions"| ASR
    CLI3 -->|"/v1/chat/completions"| LLMSRV
    PG --> DOM
```

```mermaid
flowchart LR
    WK2["worker.Processor"]
    SC["speech.Client"]
    LC["llm.Client"]
    SM["speech.Mock"]
    SW["speech.Whisper"]
    LM["llm.Mock"]
    LL["llm.LlamaCpp"]

    WK2 --> SC
    WK2 --> LC
    SC -.->|SPEECH_PROVIDER=mock| SM
    SC -.->|SPEECH_PROVIDER=whisper| SW
    LC -.->|LLM_PROVIDER=mock| LM
    LC -.->|LLM_PROVIDER=llamacpp| LL
```

Правило зависимостей: `cli → service → domain`, инфраструктура знает только про
`domain`. Внешние пакеты (`pgx`, `goose`, `cobra`, `yaml`) живут только в
`internal/cli`, `internal/storage/postgres` и `internal/config`. Поэтому
`internal/domain`, `internal/service` и `internal/worker` читаются без знания
библиотек. Слой клиентов тоже инфраструктурный, но внешних зависимостей у него
нет: только стандартная библиотека, `internal/client` и `internal/client/transport`.

Интерфейсы объявлены на стороне потребителя:

| Интерфейс | Где объявлен | Кто реализует |
|---|---|---|
| `Service` | `internal/cli` | `*service.Service` |
| `Worker` | `internal/cli` | `*worker.Pool` |
| `Repository` | `internal/service` | `*postgres.Store` |
| `TaskQueue` | `internal/service` | `*worker.Pool` |
| `QueueStore` | `internal/worker` | `*postgres.Store` |
| `Store` | `internal/worker` | `*postgres.Store` |
| `SpeechClient` | `internal/client/speech` | `speech.Mock`, `speech.Whisper` |
| `LLMClient` | `internal/client/llm` | `llm.Mock`, `llm.LlamaCpp` |

Два интерфейса пула отражают два пути постановки задачи: `TaskQueue` — быстрый
путь внутри процесса (`load --wait` кладёт задачу в канал напрямую), `QueueStore` —
путь через базу (`ClaimTasks`, `ReclaimStale`, `RecoverPending`).

## Модель данных

```mermaid
erDiagram
    users ||--o{ meetings : "владеет"
    meetings ||--|| processing_tasks : "задача обработки"
    meetings ||--o| transcriptions : "транскрипция"
    meetings ||--o| summaries : "выжимка"
    meetings ||--o{ qa_history : "вопросы"

    users {
        uuid id PK
        text external_id UK
        timestamptz created_at
    }
    meetings {
        uuid id PK
        uuid user_id FK
        text title
        text file_name
        text source_path
        text status
        text error
        timestamptz created_at
        timestamptz updated_at
    }
    processing_tasks {
        uuid id PK
        uuid meeting_id FK
        text status
        int attempts
        text error
        timestamptz started_at
        timestamptz finished_at
    }
    transcriptions {
        uuid meeting_id PK
        text text
        text language
        text provider
    }
    summaries {
        uuid meeting_id PK
        text text
        text provider
    }
    qa_history {
        uuid id PK
        uuid meeting_id FK
        uuid user_id FK
        text question
        text answer
    }
```

Индексы:

| Индекс | Зачем |
|---|---|
| `meetings(user_id, created_at desc)` | `list` |
| `meetings(user_id, status)` | `stats`, выборки по статусу |
| `processing_tasks(status)` | восстановление незавершённых задач |
| `processing_tasks(status, created_at)` | выборка очереди диспетчером |
| `processing_tasks(meeting_id)` UNIQUE | `status <id>`, `retry <id>`; одна встреча — одна задача |
| `qa_history(meeting_id, created_at)` | история вопросов |
| GIN `to_tsvector('russian', text)` на `transcriptions` и `summaries` | полнотекстовый `find` |

## Жизненный цикл обработки

```mermaid
stateDiagram-v2
    [*] --> created
    created --> processing: диспетчер забрал задачу (ClaimTasks)
    processing --> transcribed: транскрипция сохранена
    transcribed --> summarized: выжимка сохранена
    summarized --> completed: обработка завершена
    processing --> created: остановка приложения (Ctrl+C)
    processing --> created: аренда истекла (ReclaimStale)
    processing --> failed: ошибка клиента
    transcribed --> failed: ошибка LLM
    summarized --> failed: ошибка сохранения
    failed --> created: retry <id>
```

Граф описан в `internal/domain/status.go` и покрыт юнит-тестами. Проверку
переходов при записи выполняет инфраструктурный слой, а не модель: `ClaimTasks`
переводит только `created → processing`, `ReclaimStale` и `RequeueInterrupted` —
только `processing → created`, остальные переходы делает `markStatus` в транзакции
сохранения результата. Статус встречи и статус задачи меняются в одной транзакции:
пользователь смотрит на встречу, обработчик — на задачу, и расхождение выглядит
как зависание.

## Асинхронная обработка

```mermaid
sequenceDiagram
    participant U as Пользователь
    participant S as service
    participant DB as PostgreSQL
    participant D as worker dispatcher
    participant P as worker.Pool
    participant C as speech/LLM

    U->>S: load meeting.ogg
    S->>DB: INSERT meeting + task (одна транзакция, status=created)
    S-->>U: встреча создана, статус created
    D->>DB: ClaimTasks (FOR UPDATE SKIP LOCKED)
    DB-->>D: meeting_id, status -> processing
    D->>P: meetingID в канал
    P->>DB: SELECT transcription (есть ли с прошлой попытки)
    alt транскрипции ещё нет
        P->>C: Transcribe
        C-->>P: текст
        P->>DB: INSERT transcription + статус transcribed
    end
    P->>C: Summarize
    C-->>P: выжимка
    P->>DB: INSERT summary + summarized, затем completed
    U->>S: status <id>
    S-->>U: completed
```

**Очередь — таблица `processing_tasks`, а не канал.** Канал остался между
диспетчером и воркерами: он даёт минимальную задержку доставки, но живёт внутри
процесса и не видит задачи других процессов. База — durable inbox, общий для всех.

Захват задачи одной транзакцией:

```sql
UPDATE processing_tasks t
SET status = 'processing', attempts = attempts + 1, started_at = now()
FROM (SELECT id FROM processing_tasks
      WHERE status = 'created'
      ORDER BY created_at
      FOR UPDATE SKIP LOCKED
      LIMIT $1) picked
WHERE t.id = picked.id
RETURNING t.meeting_id
```

`SKIP LOCKED` не даёт двум процессам взять одну задачу: занятую строку второй
пропускает и берёт следующую. `attempts` растёт в момент захвата — если процесс
умрёт сразу после, попытка всё равно учтена.

Диспетчер — одна горутина в `worker.Pool`:

- `select` по трём источникам: `ctx.Done()`, тикер, `kick` (новая задача в этом
  же процессе — не ждём тик);
- пачка ограничена свободными слотами (`concurrency − active − len(queue)`),
  поэтому лишнее остаётся в `created`, а не висит в памяти;
- интервал адаптивный: `WORKER_POLL_INTERVAL` при работе, до 2 с в простое.

Лимит параллелизма задаётся числом воркеров, а не семафором: количество горутин
постоянно (`concurrency + 1`). `TASK_TIMEOUT` ограничивает весь цикл,
`SPEECH_TIMEOUT`/`LLM_TIMEOUT` — каждый вызов.

### Остановка и восстановление

| Событие | Что происходит | Кто продолжит |
|---|---|---|
| Ctrl+C / SIGTERM | `RequeueInterrupted`: задача → `created` | следующий запуск |
| процесс убит `kill -9` | задача остаётся в `processing` | `ReclaimStale` по аренде (`task_timeout + 1m`) |
| таймаут задачи, ошибка клиента | `MarkFailed`: задача → `failed` | только `retry <id>` |
| старт `serve` | `RecoverPending`: прерванные прошлым запуском → `created` | этот же процесс |

Запись итога идёт в `context.WithoutCancel` с коротким таймаутом: контекст задачи
может быть уже мёртв, а статус записать нужно.

Глобальный сброс «все `processing` → `created`» не используется: он сбрасывал бы
и задачи живого обработчика в соседнем процессе.

## Права доступа

Проверка идёт на двух уровнях, и оба обязательны:

1. **SQL.** Все пользовательские выборки фильтруются по `user_id` в `WHERE`:
   `GetMeeting`, `ListMeetings`, `DeleteMeeting`, `GetTranscription`, `GetSummary`,
   `SearchMeetings`, `ListQuestions`. Метода без `user_id` для пользовательских
   сценариев не существует.
2. **Сервис.** Материалы (`Transcription`, `Summary`, `Ask`) читаются только после
   `GetMeeting(ctx, id, userID)`. Иначе на чужой идентификатор вернулось бы
   «транскрипция ещё не готова» — это подсказка о существовании встречи.

Чужой идентификатор неотличим от несуществующего: `ErrNotFound` в обоих случаях.
Отдельно существует `GetMeetingByID` без фильтра — только для фонового обработчика,
который действует от имени системы.

## Обработка ошибок

### Ошибки внешних клиентов

`internal/client` объявляет виды сбоев: `ErrUnavailable`, `ErrTimeout`,
`ErrRejected`, `ErrInvalidRequest`. Клиент оборачивает причину в `*client.Error`,
у которого `Unwrap() []error`, поэтому одновременно работают
`errors.Is(err, client.ErrTimeout)` и `errors.Is(err, context.DeadlineExceeded)`.

Решение о повторе принимает `client.IsTemporary`. В базу попадает человеческий
текст («внешний сервис не ответил вовремя»), а подробности остаются в логах.

Соответствие «событие → вид ошибки» задано один раз в `internal/client/transport`
и общее для обоих клиентов:

| Событие | `client.Error.Kind` |
|---|---|
| ошибка сборки запроса, пустой файл | `ErrInvalidRequest` |
| `context.DeadlineExceeded`, `context.Canceled` | `ErrTimeout` (причина в `Unwrap`) |
| отказ соединения, DNS, TLS, обрыв | `ErrUnavailable` |
| 400, 401, 403, 404, 413, 422, 429 | `ErrRejected` |
| 5xx и прочие статусы | `ErrUnavailable` |
| 2xx с битым JSON | `ErrUnavailable` |
| пустой текст в успешном ответе | `ErrRejected` |

Тело ошибки ограничено 4 КиБ, успешный ответ — 8 МиБ: сообщение об ошибке
попадает в лог, а в память не затягивается бесконечный поток. Повторов внутри
клиента нет: повтор — осознанное решение пользователя (`retry <id>`).

### Прочие ошибки

- `domain.ErrNotFound / ErrValidation / ErrInvalidTransition` — проверяются через
  `errors.Is` в сервисе и CLI, текст ошибки не разбирается.
- Ошибки БД оборачиваются с указанием операции (`fmt.Errorf("...: %w", err)`),
  наружу отдаётся текст без строки подключения.
- `ErrNotReady` отделяет «ещё обрабатывается» от «не найдено».
- CLI возвращает ошибку в `main`, печатает её один раз в stderr, ставит код 1.

## Конфигурация

Три источника, применяются по порядку: умолчания → YAML (`CONFIG_FILE`) →
переменные окружения. Проверка диапазонов и форматов выполняется для любого
источника, все найденные проблемы возвращаются одной ошибкой. Пароль из `DB_DSN`
редактируется перед попаданием в текст ошибки.

## Внешние клиенты

`main.go` выбирает реализации по `SPEECH_PROVIDER` и `LLM_PROVIDER`; ни
`service`, ни `worker`, ни `domain` о конкретном провайдере не знают.

| Провайдер | Реализация | Протокол | По умолчанию |
|---|---|---|---|
| `mock` | `speech.Mock`, `llm.Mock` | нет сети | да |
| `whisper` | `speech.Whisper` | `POST {base_url}/audio/transcriptions` | — |
| `llamacpp` | `llm.LlamaCpp` | `POST {base_url}/chat/completions` | — |

`mock` остаётся умолчанием: тесты и демонстрация работают без моделей и сети.
Неизвестное значение провайдера отсекает ещё конфигурация, поэтому до фабрики
`newSpeechClient`/`newLLMClient` дело не доходит.

### Провайдер в базе

`Provider()` реальных клиентов включает модель: `whisper/<model>` и
`llamacpp/<model>`. В `transcriptions.provider` и `summaries.provider` видно,
какая модель дала результат, — это важно при смене GGUF или ASR-модели.

### Speech: speaches / faster-whisper

Клиент — тонкий адаптер OpenAI-совместимого ASR. Файл до 200 МиБ не читается в
память: он уходит в `multipart/form-data` потоком через `io.Pipe`, поэтому
часовая встреча не меняет потребление памяти процесса. MIME выбирается по
расширению (`.ogg/.opus`, `.mp3`, `.wav`, `.m4a`, `.flac`). `vad_filter=false`
передаётся всегда: с включённым VAD Whisper теряет пунктуацию, а распознавание
на тестовом файле заняло 50 с вместо 18.

### LLM: llama-server

`LlamaCpp` работает с любым OpenAI-совместимым сервером: llama-server, Ollama,
LM Studio, vLLM — меняется только `LLM_BASE_URL`. `context_tokens` — бюджет
промпта на стороне клиента, а не управление сервером: размер контекста llama.cpp
задаётся при запуске (`--ctx-size`), и в запросе его не поменять.

```text
Summarize
  ├─ укладывается в бюджет ──▶ один запрос с полным промптом протокола
  └─ нет ──▶ нарезка по абзацам → предложениям → жёстко по рунам
             каждый фрагмент отдельным запросом → заметки
             повторное сжатие заметок (до 3 раундов) → финальный протокол

Answer
  └─ контекст больше бюджета ──▶ оставляем начало (2/3) и конец (1/3)
```

Оценка объёма консервативная (`руны / 2` — завышение для русского BPE): лучше
лишний фрагмент, чем ошибка переполнения контекста. Конец контекста
сохраняется специально — `service.Ask` дописывает выжимку в конец, а решения
и договорённости обычно находятся там. Запросы последовательные: llama-server
запущен с `--parallel 1`, параллельность только создаст очередь. `LLM_TIMEOUT`
покрывает весь `Summarize`, включая все фрагменты, а не один HTTP-вызов.

### Ограничения живого стенда

| Что | Факт |
|---|---|
| Модель LLM | Qwen3-Coder-30B-A3B IQ3_XXS, ~12 ГБ, `--ctx-size 62000` |
| Модель ASR | `Systran/faster-whisper-large-v3`, int8 на GPU, ~3 ГБ |
| VRAM | 16 ГБ на обе модели: работает, но запас небольшой |
| Параллелизм | `WORKER_CONCURRENCY=1` — у llama-server `--parallel 1` |
| Скорость | 89 с аудио → 18 с распознавания, протокол ~67 с |

### Добавление провайдера

Не меняет ни `service`, ни `worker`: нужно объявить структуру с методами
интерфейса (`Transcribe`/`Provider` или `Summarize`/`Answer`/`Provider`),
добавить константу в `config`, ветку в `newSpeechClient`/`newLLMClient`, поля
в валидацию и таблицу README.
