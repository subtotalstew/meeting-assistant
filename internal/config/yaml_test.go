package config

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// writeConfig создаёт временный YAML-файл и делает его активным.
func writeConfig(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("подготовка конфигурации: %v", err)
	}

	t.Setenv(FileEnv, path)
	return path
}

const fullConfig = `
database:
  dsn: postgres://app:secret@db.local:6543/meetings?sslmode=require
  max_conns: 25
  conn_timeout: 2s
logging:
  level: debug
  format: text
speech:
  provider: whisper
  base_url: http://asr.local:9000/v1
  model: Systran/faster-whisper-medium
  language: en
  timeout: 30s
llm:
  provider: llamacpp
  base_url: http://llm.local:9001/v1
  model: qwen3-32b
  language: en
  temperature: 0.7
  max_tokens: 2048
  context_tokens: 32000
  timeout: 2m
worker:
  concurrency: 6
  queue_size: 128
  task_timeout: 5m
  poll_interval: 1s
service:
  allowed_extensions: [.ogg, .mp3, .wav]
  list_limit: 30
  search_limit: 15
shutdown_timeout: 20s
auto_migrate: false
max_file_size: 1048576
`

func TestLoadFromFile(t *testing.T) {
	resetEnv(t)
	writeConfig(t, fullConfig)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() вернул ошибку: %v", err)
	}

	if cfg.Database.DSN != "postgres://app:secret@db.local:6543/meetings?sslmode=require" {
		t.Errorf("DSN = %q", cfg.Database.DSN)
	}
	if cfg.Database.MaxConns != 25 {
		t.Errorf("MaxConns = %d, ожидалось 25", cfg.Database.MaxConns)
	}
	if cfg.Database.ConnTimeout != 2*time.Second {
		t.Errorf("ConnTimeout = %s, ожидалось 2s", cfg.Database.ConnTimeout)
	}
	if cfg.Logger.Level != slog.LevelDebug {
		t.Errorf("Level = %s, ожидался debug", cfg.Logger.Level)
	}
	if cfg.Logger.Format != FormatText {
		t.Errorf("Format = %q", cfg.Logger.Format)
	}
	if cfg.Speech.Provider != ProviderWhisper || cfg.Speech.Timeout != 30*time.Second {
		t.Errorf("Speech = %+v", cfg.Speech)
	}
	if cfg.Speech.BaseURL != "http://asr.local:9000/v1" || cfg.Speech.Model != "Systran/faster-whisper-medium" || cfg.Speech.Language != "en" {
		t.Errorf("Speech = %+v", cfg.Speech)
	}
	if cfg.LLM.Provider != ProviderLlamaCpp || cfg.LLM.Timeout != 2*time.Minute {
		t.Errorf("LLM = %+v", cfg.LLM)
	}
	if cfg.LLM.BaseURL != "http://llm.local:9001/v1" || cfg.LLM.Model != "qwen3-32b" || cfg.LLM.Language != "en" {
		t.Errorf("LLM = %+v", cfg.LLM)
	}
	if cfg.LLM.Temperature != 0.7 || cfg.LLM.MaxTokens != 2048 || cfg.LLM.ContextTokens != 32000 {
		t.Errorf("LLM = %+v", cfg.LLM)
	}
	if cfg.Worker.Concurrency != 6 || cfg.Worker.QueueSize != 128 || cfg.Worker.TaskTimeout != 5*time.Minute {
		t.Errorf("Worker = %+v", cfg.Worker)
	}
	if cfg.Worker.PollInterval != time.Second {
		t.Errorf("Worker.PollInterval = %s, ожидалось 1s", cfg.Worker.PollInterval)
	}
	if cfg.ShutdownTimeout != 20*time.Second {
		t.Errorf("ShutdownTimeout = %s", cfg.ShutdownTimeout)
	}
	if cfg.AutoMigrate {
		t.Error("AutoMigrate = true, ожидалось false")
	}
	if cfg.MaxFileSize != 1048576 {
		t.Errorf("MaxFileSize = %d, ожидалось 1048576", cfg.MaxFileSize)
	}
	if cfg.Service.ListLimit != 30 || cfg.Service.SearchLimit != 15 {
		t.Errorf("Service = %+v", cfg.Service)
	}
	if got := strings.Join(cfg.Service.AllowedExtensions, " "); got != ".ogg .mp3 .wav" {
		t.Errorf("AllowedExtensions = %q", got)
	}
}

// Окружение должно побеждать файл: в контейнере так проще переопределить пару ключей.
func TestEnvOverridesFile(t *testing.T) {
	resetEnv(t)
	writeConfig(t, fullConfig)

	t.Setenv("WORKER_CONCURRENCY", "2")
	t.Setenv("LOG_LEVEL", "error")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() вернул ошибку: %v", err)
	}

	if cfg.Worker.Concurrency != 2 {
		t.Errorf("Concurrency = %d, ожидалось 2 из окружения", cfg.Worker.Concurrency)
	}
	if cfg.Logger.Level != slog.LevelError {
		t.Errorf("Level = %s, ожидался error из окружения", cfg.Logger.Level)
	}
	// Остальные поля файла не должны пострадать.
	if cfg.Worker.QueueSize != 128 {
		t.Errorf("QueueSize = %d, ожидалось 128 из файла", cfg.Worker.QueueSize)
	}
}

// Пустой файл не должен затирать значения по умолчанию.
func TestEmptyFileKeepsDefaults(t *testing.T) {
	resetEnv(t)
	writeConfig(t, "")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() вернул ошибку: %v", err)
	}

	if cfg.Database.MaxConns != defaultMaxConns || cfg.Worker.Concurrency != defaultConcurrency {
		t.Errorf("значения по умолчанию потерялись: %+v", cfg)
	}
}

func TestFileErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
		wantIn  string
	}{
		{
			name:    "неизвестный ключ",
			content: "worker:\n  concurrencyy: 4\n",
			wantIn:  "concurrencyy",
		},
		{
			name:    "длительность без единиц",
			content: "database:\n  conn_timeout: 5\n",
			wantIn:  "длительность",
		},
		{
			name:    "неизвестный провайдер",
			content: "llm:\n  provider: openai\n",
			wantIn:  "llm.provider",
		},
		{
			name:    "значение вне диапазона",
			content: "worker:\n  concurrency: 500\n",
			wantIn:  "worker.concurrency",
		},
		{
			name:    "контекст не больше ответа",
			content: "llm:\n  max_tokens: 4096\n  context_tokens: 4096\n",
			wantIn:  "llm.context_tokens",
		},
		{
			name:    "пустая модель реального клиента",
			content: "llm:\n  provider: llamacpp\n  model: \"\"\n",
			wantIn:  "llm.model",
		},
		{
			name:    "кривой URL клиента",
			content: "speech:\n  base_url: ftp://asr.local/v1\n",
			wantIn:  "speech.base_url",
		},
		{
			name:    "неизвестный уровень логов",
			content: "logging:\n  level: loud\n",
			wantIn:  "logging.level",
		},
		{
			name:    "неизвестный формат логов",
			content: "logging:\n  format: yaml\n",
			wantIn:  "logging.format",
		},
		{
			name: "расширение из одних точек",
			content: `service:
  allowed_extensions: [".ogg", ".."]
`,
			wantIn: "service.allowed_extensions",
		},
		{
			name:    "слишком маленький предел файла",
			content: "max_file_size: 1024\n",
			wantIn:  "max_file_size",
		},
		{
			name:    "пустой список расширений",
			content: "service:\n  allowed_extensions: []\n",
			wantIn:  "service.allowed_extensions",
		},
		{
			name:    "ноль в списке встреч",
			content: "service:\n  list_limit: 0\n",
			wantIn:  "service.list_limit",
		},
		{
			name:    "опечатка в ключе service",
			content: "service:\n  list_limits: 10\n",
			wantIn:  "list_limits",
		},
		{
			name:    "битый yaml",
			content: "database: [\n",
			wantIn:  "разбор файла",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			resetEnv(t)
			path := writeConfig(t, tc.content)

			_, err := Load()
			if err == nil {
				t.Fatal("ожидалась ошибка конфигурации")
			}
			if !strings.Contains(err.Error(), tc.wantIn) {
				t.Errorf("в ошибке нет %q: %v", tc.wantIn, err)
			}
			if !strings.Contains(err.Error(), path) {
				t.Errorf("в ошибке нет пути к файлу: %v", err)
			}
		})
	}
}

func TestMissingFile(t *testing.T) {
	resetEnv(t)

	t.Setenv(FileEnv, filepath.Join(t.TempDir(), "nope.yaml"))

	_, err := Load()
	if err == nil {
		t.Fatal("ожидалась ошибка чтения файла")
	}
	if !strings.Contains(err.Error(), "nope.yaml") {
		t.Errorf("в ошибке нет имени файла: %v", err)
	}
}

// Пароль из файла не должен попадать в сообщение об ошибке.
func TestFileRedactsCredentials(t *testing.T) {
	resetEnv(t)
	writeConfig(t, "database:\n  dsn: mysql://user:supersecret@localhost/db\n")

	_, err := Load()
	if err == nil {
		t.Fatal("ожидалась ошибка конфигурации")
	}
	if strings.Contains(err.Error(), "supersecret") {
		t.Fatalf("пароль попал в текст ошибки: %v", err)
	}
}

func TestFileWithoutFileUsesDefaults(t *testing.T) {
	resetEnv(t)

	cfg, err := Load()
	if err != nil {
		t.Fatalf("Load() вернул ошибку: %v", err)
	}
	if cfg.Database.DSN != defaultDSN {
		t.Errorf("DSN = %q", cfg.Database.DSN)
	}
}
