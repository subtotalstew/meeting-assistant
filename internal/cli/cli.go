// Package cli — слой пользовательского интерфейса.
//
// Здесь только разбор аргументов и вывод: команды вызывают методы сервиса
// и ничего не знают ни про базу, ни про внешние API. Поэтому CLI можно заменить
// на VK-бота или Telegram-бота, не меняя бизнес-логику.
package cli

import (
	"context"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/google/uuid"

	"github.com/subtotalstew/meeting-assistant/internal/domain"
	"github.com/subtotalstew/meeting-assistant/internal/service"
)

// Значения по умолчанию для флагов команд.
const (
	defaultWaitTimeout = 5 * time.Minute
)

// pollInterval — период опроса статуса при ожидании обработки.
// Переменная, а не константа: тесты уменьшают её, чтобы не ждать в реальном времени.
var pollInterval = 300 * time.Millisecond

// Service — то, что CLI нужно от бизнес-логики.
//
// Интерфейс объявлен на стороне потребителя: команды можно тестировать на фейке,
// не поднимая PostgreSQL и не вызывая внешние сервисы.
type Service interface {
	EnsureUser(ctx context.Context, externalID string) (domain.User, error)
	LoadMeeting(ctx context.Context, userID uuid.UUID, path string) (domain.Meeting, error)
	ListMeetings(ctx context.Context, userID uuid.UUID, limit int) ([]domain.MeetingItem, error)
	Status(ctx context.Context, userID, meetingID uuid.UUID) (service.MeetingStatus, error)
	Transcription(ctx context.Context, userID, meetingID uuid.UUID) (domain.Transcription, error)
	Summary(ctx context.Context, userID, meetingID uuid.UUID) (domain.Summary, error)
	Search(ctx context.Context, userID uuid.UUID, query string) ([]domain.SearchHit, error)
	Ask(ctx context.Context, userID, meetingID uuid.UUID, question string) (string, error)
	Retry(ctx context.Context, userID, meetingID uuid.UUID) (service.RetryResult, error)
	DeleteMeeting(ctx context.Context, userID, meetingID uuid.UUID) error
	Stats(ctx context.Context, userID uuid.UUID) (domain.Stats, error)
}

// Worker — управление фоновой обработкой.
//
// Воркеры живут в том же процессе, что и CLI, поэтому пул запускают только те
// команды, которым нужна обработка (load, serve), а остальные его не трогают.
type Worker interface {
	Start(ctx context.Context)
	Stop(ctx context.Context) error
	Recover(ctx context.Context) error
}

// defaultShutdownTimeout — сколько ждём остановки пула из оболочки,
// если таймаут не передан снаружи.
const defaultShutdownTimeout = 15 * time.Second

// Options — зависимости и настройки CLI.
//
// Отдельная структура вместо длинного списка аргументов: Execute вызывают
// и main, и тесты, а состав параметров со временем только растёт.
type Options struct {
	Service Service
	Worker  Worker
	Args    []string
	Stdout  io.Writer
	Stderr  io.Writer
	// ShutdownTimeout ограничивает остановку пула при выходе из оболочки.
	// Ноль — значение по умолчанию.
	ShutdownTimeout time.Duration
}

// App — состояние CLI: зависимости и значения флагов.
type App struct {
	svc    Service
	worker Worker
	stdout io.Writer
	stderr io.Writer
	// shutdownTimeout — предел на остановку пула при выходе из оболочки.
	shutdownTimeout time.Duration

	userID string
	// userFlag — значение --user, которое cobra записывает в параметры, а
	// currentUser читает. В оболочке флаг не повторяется в каждой строке,
	// поэтому сюда копируется userID сессии.
	userFlag      string
	jsonOutput    bool
	waitForResult bool
	waitTimeout   time.Duration
	chatMeeting   string
	// lastMeeting — последняя загруженная встреча в интерактивном режиме.
	// Нужна, чтобы status и summary в сессии не требовали идентификатор.
	lastMeeting string
	shell       bool
}

// Execute собирает команды и выполняет их.
func Execute(ctx context.Context, opts Options) error {
	app := newApp(opts)

	root := app.rootCommand()
	root.SetArgs(opts.Args)
	root.SetOut(opts.Stdout)
	root.SetErr(opts.Stderr)

	if err := root.ExecuteContext(ctx); err != nil {
		return err
	}

	// --shell — вход в интерактивный режим после однократного выполнения
	// указанной команды (или сразу, если команды не было).
	if app.shell {
		app.userID = app.userFlag
		return app.runShellAndStop(ctx, app.userID)
	}

	return nil
}

// runShellAndStop запускает оболочку и после выхода останавливает пул.
//
// Пул стартует при входе в оболочку и живёт до её конца: задача, загруженная
// в сессии, обрабатывается без отдельного serve. После выхода процесс завершается,
// поэтому воркеры останавливаются здесь. Таймаут берётся из конфигурации
// (SHUTDOWN_TIMEOUT), чтобы оболочка и serve завершались одинаково.
func (app *App) runShellAndStop(ctx context.Context, name string) error {
	err := app.runShell(ctx, name)

	if app.worker == nil {
		return err
	}

	stopCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), app.shutdownTimeout)
	defer cancel()

	if stopErr := app.worker.Stop(stopCtx); stopErr != nil && err == nil {
		return stopErr
	}

	return err
}

// newApp собирает параметры CLI. Отдельная функция нужна потому, что cobra
// записывает значения флагов в поля App в момент разбора аргументов; после
// разбора эти значения нужно прочитать и передать дальше (в оболочку).
func newApp(opts Options) *App {
	shutdown := opts.ShutdownTimeout
	if shutdown <= 0 {
		shutdown = defaultShutdownTimeout
	}

	return &App{
		svc:             opts.Service,
		worker:          opts.Worker,
		stdout:          opts.Stdout,
		stderr:          opts.Stderr,
		shutdownTimeout: shutdown,
		waitTimeout:     defaultWaitTimeout,
	}
}

// currentUser возвращает пользователя по флагу --user, создавая его при первом обращении.
//
// В оболочке --user приходит из первой команды (ma.exe start --user alice --shell):
// значение хранится в параметрах приложения, а не в флаге каждой строки.
func (a *App) currentUser(ctx context.Context) (domain.User, error) {
	externalID := strings.TrimSpace(a.userFlag)
	if externalID == "" {
		externalID = strings.TrimSpace(a.userID)
	}
	if externalID == "" {
		return domain.User{}, errors.New("не указан пользователь: добавьте флаг --user <идентификатор>")
	}

	return a.svc.EnsureUser(ctx, externalID)
}

// parseMeetingID разбирает идентификатор встречи из аргумента команды.
func parseMeetingID(value string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(value))
	if err != nil {
		return uuid.Nil, errors.New("некорректный идентификатор встречи: ожидается UUID")
	}
	return id, nil
}
