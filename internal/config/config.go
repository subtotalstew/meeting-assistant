// Package config загружает настройки приложения.
//
// Источников три, и применяются они строго по порядку: значения по умолчанию,
// YAML-файл, переменные окружения. Окружение побеждает файл, потому что в
// контейнере и CI проще переопределить пару ключей, чем править файл.
// Некорректная настройка — отказ стартовать: молча подставленный дефолт вместо
// опечатки в DSN означает работу не с той базой, а это дороже падения на старте.
package config

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
)

// FileEnv — переменная окружения с путём к YAML-файлу настроек.
const FileEnv = "CONFIG_FILE"

// Поддерживаемые форматы логов.
const (
	FormatJSON = "json"
	FormatText = "text"
)

// Провайдеры внешних клиентов.
const (
	ProviderMock     = "mock"
	ProviderLlamaCpp = "llamacpp"
	ProviderWhisper  = "whisper"
)

// Значения по умолчанию. Они попадают в Config, если ни файл, ни окружение
// не задают поле явно.
const (
	defaultDSN             = "postgres://meeting:meeting@localhost:5432/meeting?sslmode=disable"
	defaultMaxConns        = 10
	defaultConnTimeout     = 5 * time.Second
	defaultShutdownTimeout = 15 * time.Second
	defaultSpeechTimeout   = 10 * time.Minute
	defaultLLMTimeout      = 10 * time.Minute
	defaultConcurrency     = 4
	defaultQueueSize       = 64
	defaultTaskTimeout     = 10 * time.Minute
	defaultPollInterval    = 500 * time.Millisecond
	defaultLogFormat       = FormatJSON

	defaultSpeechProvider = ProviderMock
	defaultSpeechBaseURL  = "http://127.0.0.1:8000/v1"
	defaultSpeechModel    = "Systran/faster-whisper-large-v3"
	defaultSpeechLanguage = "ru"

	defaultLLMProvider      = ProviderMock
	defaultLLMBaseURL       = "http://127.0.0.1:8080/v1"
	defaultLLMModel         = "qwen3-coder"
	defaultLLMLanguage      = "ru"
	defaultLLMTemperature   = 0.2
	defaultLLMMaxTokens     = 1024
	defaultLLMContextTokens = 60000

	// defaultMaxFileSize — предел размера загружаемого файла, если он не задан.
	defaultMaxFileSize = 200 << 20 // 200 MiB

	// defaultListLimit — сколько встреч отдаёт list по умолчанию.
	defaultListLimit = 100
	// defaultSearchLimit — предел числа результатов поиска по умолчанию.
	defaultSearchLimit = 50
)

// defaultAllowedExtensions — расширения, которые принимает load по умолчанию.
var defaultAllowedExtensions = []string{".ogg", ".mp3", ".wav", ".m4a", ".opus", ".flac", ".txt"}

// Config — полная конфигурация приложения.
type Config struct {
	Database        Database
	Logger          Logger
	Speech          Speech
	LLM             LLM
	Worker          Worker
	Service         Service
	ShutdownTimeout time.Duration
	AutoMigrate     bool
	// MaxFileSize — предел размера загружаемого файла встречи в байтах.
	MaxFileSize int64
}

// Database — параметры подключения к PostgreSQL.
type Database struct {
	DSN         string
	MaxConns    int32
	ConnTimeout time.Duration
}

// Logger — параметры структурированного логирования.
type Logger struct {
	Level  slog.Level
	Format string
}

// Client — общие настройки внешнего клиента (speech или LLM).
type Client struct {
	// Provider — имя реализации.
	Provider string
	// Timeout — предел на один вызов внешнего сервиса.
	Timeout time.Duration
}

// Speech — настройки распознавания речи.
type Speech struct {
	Client
	// BaseURL — база OpenAI-совместимого ASR без /audio/transcriptions.
	BaseURL string
	// Model — идентификатор модели на сервере.
	Model string
	// Language — подсказка языка для распознавания.
	Language string
}

// LLM — настройки генерации текста.
type LLM struct {
	Client
	// BaseURL — база OpenAI-совместимого API без /chat/completions.
	BaseURL string
	// Model — alias модели на сервере.
	Model string
	// Language — язык ответа.
	Language string
	// Temperature — температура генерации.
	Temperature float64
	// MaxTokens — максимум токенов ответа.
	MaxTokens int
	// ContextTokens — бюджет промпта в токенах.
	ContextTokens int
}

// Worker — настройки фоновой обработки.
type Worker struct {
	// Concurrency — сколько встреч обрабатывается одновременно.
	// Это же значение ограничивает число горутин обработки.
	Concurrency int
	// QueueSize — размер буфера очереди задач.
	QueueSize int
	// TaskTimeout — предел на весь цикл обработки одной встречи.
	TaskTimeout time.Duration
	// PollInterval — период опроса очереди в базе диспетчером.
	PollInterval time.Duration
}

// Service — настройки прикладных сценариев.
type Service struct {
	// AllowedExtensions — расширения, которые принимает load.
	AllowedExtensions []string
	// ListLimit — сколько встреч отдавать в list.
	ListLimit int
	// SearchLimit — предел числа результатов поиска.
	SearchLimit int
}

// defaults возвращает конфигурацию со значениями по умолчанию.
func defaults() Config {
	return Config{
		Database: Database{
			DSN:         defaultDSN,
			MaxConns:    defaultMaxConns,
			ConnTimeout: defaultConnTimeout,
		},
		Logger: Logger{
			Level:  slog.LevelInfo,
			Format: defaultLogFormat,
		},
		Speech: Speech{
			Client: Client{
				Provider: defaultSpeechProvider,
				Timeout:  defaultSpeechTimeout,
			},
			BaseURL:  defaultSpeechBaseURL,
			Model:    defaultSpeechModel,
			Language: defaultSpeechLanguage,
		},
		LLM: LLM{
			Client: Client{
				Provider: defaultLLMProvider,
				Timeout:  defaultLLMTimeout,
			},
			BaseURL:       defaultLLMBaseURL,
			Model:         defaultLLMModel,
			Language:      defaultLLMLanguage,
			Temperature:   defaultLLMTemperature,
			MaxTokens:     defaultLLMMaxTokens,
			ContextTokens: defaultLLMContextTokens,
		},
		Worker: Worker{
			Concurrency:  defaultConcurrency,
			QueueSize:    defaultQueueSize,
			TaskTimeout:  defaultTaskTimeout,
			PollInterval: defaultPollInterval,
		},
		Service: Service{
			AllowedExtensions: append([]string(nil), defaultAllowedExtensions...),
			ListLimit:         defaultListLimit,
			SearchLimit:       defaultSearchLimit,
		},
		ShutdownTimeout: defaultShutdownTimeout,
		AutoMigrate:     true,
		MaxFileSize:     defaultMaxFileSize,
	}
}

// Load собирает конфигурацию из значений по умолчанию, YAML-файла и окружения.
//
// Все найденные проблемы возвращаются одной ошибкой, обёрнутой в ErrInvalidConfig:
// пользователь должен увидеть полный список опечаток сразу, а не по одной за запуск.
func Load() (Config, error) {
	cfg := defaults()

	path := strings.TrimSpace(os.Getenv(FileEnv))
	if path != "" {
		if err := applyFile(&cfg, path); err != nil {
			return Config{}, err
		}
	}

	envLoader := &env{}
	envLoader.apply(&cfg)

	if err := errors.Join(envLoader.errs...); err != nil {
		return Config{}, err
	}

	if err := cfg.validate(); err != nil {
		// Проверка не знает, откуда пришло значение, поэтому источник дописываем
		// здесь: иначе непонятно, искать опечатку в файле или в окружении.
		if path != "" {
			return Config{}, fmt.Errorf("%s: %w", path, err)
		}
		return Config{}, err
	}

	return cfg, nil
}
