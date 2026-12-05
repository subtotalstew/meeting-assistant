package config

import (
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"
)

// envKeys — все переменные, которые читает Load. Перед каждым тестом их надо
// сбросить, иначе результат зависит от окружения машины разработчика.
var envKeys = []string{
	"DB_DSN",
	"DB_MAX_CONNS",
	"DB_CONN_TIMEOUT",
	"LOG_LEVEL",
	"LOG_FORMAT",
	"SHUTDOWN_TIMEOUT",
	"AUTO_MIGRATE",
	"SPEECH_PROVIDER",
	"SPEECH_BASE_URL",
	"SPEECH_MODEL",
	"SPEECH_LANGUAGE",
	"SPEECH_TIMEOUT",
	"LLM_PROVIDER",
	"LLM_BASE_URL",
	"LLM_MODEL",
	"LLM_LANGUAGE",
	"LLM_TEMPERATURE",
	"LLM_MAX_TOKENS",
	"LLM_CONTEXT_TOKENS",
	"LLM_TIMEOUT",
	"WORKER_CONCURRENCY",
	"WORKER_QUEUE_SIZE",
	"TASK_TIMEOUT",
	"WORKER_POLL_INTERVAL",
	"MAX_FILE_SIZE",
	"ALLOWED_EXTENSIONS",
	"LIST_LIMIT",
	"SEARCH_LIMIT",
	"CONFIG_FILE",
}

func resetEnv(t *testing.T) {
	t.Helper()
	for _, key := range envKeys {
		t.Setenv(key, "")
	}
}

func TestLoadDefaults(t *testing.T) {
	resetEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() вернул ошибку: %v", err)
	}

	if cfg.Database.DSN != defaultDSN {
		t.Errorf("DSN = %q, ожидался %q", cfg.Database.DSN, defaultDSN)
	}
	if cfg.Database.MaxConns != defaultMaxConns {
		t.Errorf("MaxConns = %d, ожидалось %d", cfg.Database.MaxConns, defaultMaxConns)
	}
	if cfg.Database.ConnTimeout != defaultConnTimeout {
		t.Errorf("ConnTimeout = %s, ожидалось %s", cfg.Database.ConnTimeout, defaultConnTimeout)
	}
	if cfg.Logger.Level != slog.LevelInfo {
		t.Errorf("Level = %s, ожидался info", cfg.Logger.Level)
	}
	if cfg.Logger.Format != FormatJSON {
		t.Errorf("Format = %q, ожидался %q", cfg.Logger.Format, FormatJSON)
	}
	if cfg.ShutdownTimeout != defaultShutdownTimeout {
		t.Errorf("ShutdownTimeout = %s, ожидалось %s", cfg.ShutdownTimeout, defaultShutdownTimeout)
	}
	if !cfg.AutoMigrate {
		t.Error("AutoMigrate = false, ожидалось true")
	}
	if cfg.Speech.Provider != ProviderMock {
		t.Errorf("Speech.Provider = %q, ожидался %q", cfg.Speech.Provider, ProviderMock)
	}
	if cfg.Speech.Timeout != 10*time.Minute {
		t.Errorf("Speech.Timeout = %s, ожидалось 10m", cfg.Speech.Timeout)
	}
	if cfg.Speech.BaseURL != defaultSpeechBaseURL || cfg.Speech.Model != defaultSpeechModel || cfg.Speech.Language != defaultSpeechLanguage {
		t.Errorf("Speech = %+v", cfg.Speech)
	}
	if cfg.LLM.Provider != ProviderMock {
		t.Errorf("LLM.Provider = %q, ожидался %q", cfg.LLM.Provider, ProviderMock)
	}
	if cfg.LLM.Timeout != 10*time.Minute {
		t.Errorf("LLM.Timeout = %s, ожидалось 10m", cfg.LLM.Timeout)
	}
	if cfg.LLM.BaseURL != defaultLLMBaseURL || cfg.LLM.Model != defaultLLMModel || cfg.LLM.Language != defaultLLMLanguage {
		t.Errorf("LLM = %+v", cfg.LLM)
	}
	if cfg.LLM.Temperature != defaultLLMTemperature || cfg.LLM.MaxTokens != defaultLLMMaxTokens || cfg.LLM.ContextTokens != defaultLLMContextTokens {
		t.Errorf("LLM = %+v", cfg.LLM)
	}
	if cfg.Worker.Concurrency != defaultConcurrency {
		t.Errorf("Worker.Concurrency = %d, ожидалось %d", cfg.Worker.Concurrency, defaultConcurrency)
	}
	if cfg.Worker.QueueSize != defaultQueueSize {
		t.Errorf("Worker.QueueSize = %d, ожидалось %d", cfg.Worker.QueueSize, defaultQueueSize)
	}
	if cfg.Worker.TaskTimeout != defaultTaskTimeout {
		t.Errorf("Worker.TaskTimeout = %s, ожидалось %s", cfg.Worker.TaskTimeout, defaultTaskTimeout)
	}
	if cfg.Worker.PollInterval != defaultPollInterval {
		t.Errorf("Worker.PollInterval = %s, ожидалось %s", cfg.Worker.PollInterval, defaultPollInterval)
	}
	if cfg.MaxFileSize != defaultMaxFileSize {
		t.Errorf("MaxFileSize = %d, ожидалось %d", cfg.MaxFileSize, defaultMaxFileSize)
	}
	if cfg.Service.ListLimit != defaultListLimit || cfg.Service.SearchLimit != defaultSearchLimit {
		t.Errorf("Service = %+v", cfg.Service)
	}
	if strings.Join(cfg.Service.AllowedExtensions, " ") != strings.Join(defaultAllowedExtensions, " ") {
		t.Errorf("AllowedExtensions = %v, ожидалось %v", cfg.Service.AllowedExtensions, defaultAllowedExtensions)
	}
}

func TestLoadOverrides(t *testing.T) {
	resetEnv(t)
	t.Setenv("DB_DSN", "postgres://user:pass@db:6543/meetings?sslmode=require")
	t.Setenv("DB_MAX_CONNS", "42")
	t.Setenv("DB_CONN_TIMEOUT", "2s")
	t.Setenv("LOG_LEVEL", "DEBUG")
	t.Setenv("LOG_FORMAT", "TEXT")
	t.Setenv("SHUTDOWN_TIMEOUT", "3s")
	t.Setenv("AUTO_MIGRATE", "false")
	t.Setenv("SPEECH_PROVIDER", "WHISPER")
	t.Setenv("SPEECH_BASE_URL", "http://asr.local:9000/v1")
	t.Setenv("SPEECH_MODEL", "Systran/faster-whisper-medium")
	t.Setenv("SPEECH_LANGUAGE", "en")
	t.Setenv("SPEECH_TIMEOUT", "30s")
	t.Setenv("LLM_PROVIDER", "LLAMACPP")
	t.Setenv("LLM_BASE_URL", "http://llm.local:9001/v1")
	t.Setenv("LLM_MODEL", "qwen3-32b")
	t.Setenv("LLM_LANGUAGE", "en")
	t.Setenv("LLM_TEMPERATURE", "0.7")
	t.Setenv("LLM_MAX_TOKENS", "2048")
	t.Setenv("LLM_CONTEXT_TOKENS", "32000")
	t.Setenv("LLM_TIMEOUT", "2m")
	t.Setenv("WORKER_CONCURRENCY", "7")
	t.Setenv("WORKER_QUEUE_SIZE", "128")
	t.Setenv("TASK_TIMEOUT", "5m")
	t.Setenv("WORKER_POLL_INTERVAL", "1s")
	t.Setenv("MAX_FILE_SIZE", "1048576")
	t.Setenv("ALLOWED_EXTENSIONS", ".OGG, .mp3 , .wav")
	t.Setenv("LIST_LIMIT", "42")
	t.Setenv("SEARCH_LIMIT", "17")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() вернул ошибку: %v", err)
	}

	if cfg.Database.DSN != "postgres://user:pass@db:6543/meetings?sslmode=require" {
		t.Errorf("DSN = %q", cfg.Database.DSN)
	}
	if cfg.Database.MaxConns != 42 {
		t.Errorf("MaxConns = %d, ожидалось 42", cfg.Database.MaxConns)
	}
	if cfg.Database.ConnTimeout != 2*time.Second {
		t.Errorf("ConnTimeout = %s, ожидалось 2s", cfg.Database.ConnTimeout)
	}
	// Значения регистронезависимы: DEBUG и TEXT должны приниматься.
	if cfg.Logger.Level != slog.LevelDebug {
		t.Errorf("Level = %s, ожидался debug", cfg.Logger.Level)
	}
	if cfg.Logger.Format != FormatText {
		t.Errorf("Format = %q, ожидался %q", cfg.Logger.Format, FormatText)
	}
	if cfg.ShutdownTimeout != 3*time.Second {
		t.Errorf("ShutdownTimeout = %s, ожидалось 3s", cfg.ShutdownTimeout)
	}
	if cfg.AutoMigrate {
		t.Error("AutoMigrate = true, ожидалось false")
	}
	if cfg.Speech.Provider != ProviderWhisper {
		t.Errorf("Speech.Provider = %q, ожидался %q", cfg.Speech.Provider, ProviderWhisper)
	}
	if cfg.Speech.BaseURL != "http://asr.local:9000/v1" || cfg.Speech.Model != "Systran/faster-whisper-medium" || cfg.Speech.Language != "en" {
		t.Errorf("Speech = %+v", cfg.Speech)
	}
	if cfg.Speech.Timeout != 30*time.Second {
		t.Errorf("Speech.Timeout = %s, ожидалось 30s", cfg.Speech.Timeout)
	}
	if cfg.LLM.Provider != ProviderLlamaCpp {
		t.Errorf("LLM.Provider = %q, ожидался %q", cfg.LLM.Provider, ProviderLlamaCpp)
	}
	if cfg.LLM.BaseURL != "http://llm.local:9001/v1" || cfg.LLM.Model != "qwen3-32b" || cfg.LLM.Language != "en" {
		t.Errorf("LLM = %+v", cfg.LLM)
	}
	if cfg.LLM.Temperature != 0.7 || cfg.LLM.MaxTokens != 2048 || cfg.LLM.ContextTokens != 32000 {
		t.Errorf("LLM = %+v", cfg.LLM)
	}
	if cfg.LLM.Timeout != 2*time.Minute {
		t.Errorf("LLM.Timeout = %s, ожидалось 2m", cfg.LLM.Timeout)
	}
	if cfg.Worker.Concurrency != 7 {
		t.Errorf("Worker.Concurrency = %d, ожидалось 7", cfg.Worker.Concurrency)
	}
	if cfg.Worker.QueueSize != 128 {
		t.Errorf("Worker.QueueSize = %d, ожидалось 128", cfg.Worker.QueueSize)
	}
	if cfg.Worker.TaskTimeout != 5*time.Minute {
		t.Errorf("Worker.TaskTimeout = %s, ожидалось 5m", cfg.Worker.TaskTimeout)
	}
	if cfg.Worker.PollInterval != time.Second {
		t.Errorf("Worker.PollInterval = %s, ожидалось 1s", cfg.Worker.PollInterval)
	}
	if cfg.MaxFileSize != 1048576 {
		t.Errorf("MaxFileSize = %d, ожидалось 1048576", cfg.MaxFileSize)
	}
	// Расширения нормализуются: регистр приводится к нижнему, пробелы убираются.
	if got := strings.Join(cfg.Service.AllowedExtensions, " "); got != ".ogg .mp3 .wav" {
		t.Errorf("AllowedExtensions = %q", got)
	}
	if cfg.Service.ListLimit != 42 || cfg.Service.SearchLimit != 17 {
		t.Errorf("Service = %+v", cfg.Service)
	}
}

func TestLoadInvalid(t *testing.T) {
	cases := []struct {
		name  string
		key   string
		value string
	}{
		{name: "не целое число", key: "DB_MAX_CONNS", value: "много"},
		{name: "ниже диапазона", key: "DB_MAX_CONNS", value: "0"},
		{name: "выше диапазона", key: "DB_MAX_CONNS", value: "1000"},
		{name: "длительность без единиц", key: "DB_CONN_TIMEOUT", value: "5"},
		{name: "неизвестный уровень логов", key: "LOG_LEVEL", value: "loud"},
		{name: "неизвестный формат логов", key: "LOG_FORMAT", value: "yaml"},
		{name: "не булево значение", key: "AUTO_MIGRATE", value: "maybe"},
		{name: "чужая схема DSN", key: "DB_DSN", value: "mysql://user@localhost/db"},
		{name: "DSN без хоста", key: "DB_DSN", value: "postgres:///meetings"},
		{name: "неизвестный speech-провайдер", key: "SPEECH_PROVIDER", value: "salute"},
		{name: "неизвестный LLM-провайдер", key: "LLM_PROVIDER", value: "openai"},
		{name: "кривой URL speech", key: "SPEECH_BASE_URL", value: "not a url"},
		{name: "чужая схема URL LLM", key: "LLM_BASE_URL", value: "ftp://llm.local/v1"},
		{name: "температура не число", key: "LLM_TEMPERATURE", value: "hot"},
		{name: "температура выше диапазона", key: "LLM_TEMPERATURE", value: "3"},
		{name: "ноль токенов ответа", key: "LLM_MAX_TOKENS", value: "0"},
		{name: "мало токенов контекста", key: "LLM_CONTEXT_TOKENS", value: "64"},
		{name: "таймаут speech без единиц", key: "SPEECH_TIMEOUT", value: "60"},
		{name: "ноль обработчиков", key: "WORKER_CONCURRENCY", value: "0"},
		{name: "слишком много обработчиков", key: "WORKER_CONCURRENCY", value: "500"},
		{name: "нулевая очередь", key: "WORKER_QUEUE_SIZE", value: "0"},
		{name: "таймаут задачи без единиц", key: "TASK_TIMEOUT", value: "600"},
		{name: "интервал опроса ниже диапазона", key: "WORKER_POLL_INTERVAL", value: "1ms"},
		{name: "интервал опроса выше диапазона", key: "WORKER_POLL_INTERVAL", value: "1m"},
		{name: "слишком маленький файл", key: "MAX_FILE_SIZE", value: "1024"},
		{name: "слишком большой файл", key: "MAX_FILE_SIZE", value: "10737418241"},
		{name: "пустой список расширений", key: "ALLOWED_EXTENSIONS", value: " , "},
		{name: "ноль в списке встреч", key: "LIST_LIMIT", value: "0"},
		{name: "слишком большой список встреч", key: "LIST_LIMIT", value: "5000"},
		{name: "ноль в результатах поиска", key: "SEARCH_LIMIT", value: "0"},
		{name: "поиск не число", key: "SEARCH_LIMIT", value: "много"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetEnv(t)
			t.Setenv(tc.key, tc.value)

			if _, err := Load(); !errors.Is(err, ErrInvalidConfig) {
				t.Fatalf("ожидалась ошибка ErrInvalidConfig, получено: %v", err)
			}
		})
	}
}

func TestLoadReportsAllProblemsAtOnce(t *testing.T) {
	resetEnv(t)
	t.Setenv("DB_MAX_CONNS", "0")
	t.Setenv("LOG_LEVEL", "loud")

	_, err := Load()
	if err == nil {
		t.Fatal("ожидалась ошибка")
	}

	msg := err.Error()
	for _, key := range []string{"DB_MAX_CONNS", "LOG_LEVEL"} {
		if !strings.Contains(msg, key) {
			t.Errorf("в ошибке нет упоминания %s: %s", key, msg)
		}
	}
}

// Пароль не должен утекать в лог даже через сообщение об ошибке конфигурации.
func TestLoadRedactsCredentials(t *testing.T) {
	resetEnv(t)
	t.Setenv("DB_DSN", "mysql://user:supersecret@localhost/db")

	_, err := Load()
	if err == nil {
		t.Fatal("ожидалась ошибка")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("пароль попал в текст ошибки: %v", err)
	}
}
