package config

import (
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"
)

// Допустимые диапазоны значений. Проверяются для любого источника: и для файла,
// и для окружения, поэтому «правильные» границы описаны в одном месте.
const (
	connsMin, connsMax     = 1, 200
	workersMin, workersMax = 1, 64
	queueMin, queueMax     = 1, 10000

	temperatureMin, temperatureMax     = 0.0, 2.0
	maxTokensMin, maxTokensMax         = 1, 8192
	contextTokensMin, contextTokensMax = 1024, 131072
	// Минимальный запас контекста сверх ответа: место под системный промпт.
	contextTokensReserve = 1024

	// Границы размера файла встречи в байтах: 1 MiB … 10 GiB.
	maxFileSizeMin, maxFileSizeMax = 1 << 20, 10 << 30

	// Границы числа элементов в списках: list и поиск.
	listLimitMin, listLimitMax     = 1, 1000
	searchLimitMin, searchLimitMax = 1, 1000
)

// span — диапазон длительности.
type span struct {
	min time.Duration
	max time.Duration
}

var (
	connTimeoutRange     = span{100 * time.Millisecond, time.Minute}
	clientTimeoutRange   = span{time.Second, 10 * time.Minute}
	taskTimeoutRange     = span{time.Second, time.Hour}
	pollIntervalRange    = span{10 * time.Millisecond, 30 * time.Second}
	shutdownTimeoutRange = span{time.Second, 5 * time.Minute}
)

// contains сообщает, попадает ли значение в диапазон.
func (s span) contains(value time.Duration) bool {
	return value >= s.min && value <= s.max
}

// validate проверяет согласованность конфигурации после всех источников.
func (c Config) validate() error {
	var errs []error

	if err := validateDSN(c.Database.DSN); err != nil {
		errs = append(errs, err)
	}

	if c.Database.MaxConns < connsMin || c.Database.MaxConns > connsMax {
		errs = append(errs, fieldError("database.max_conns", c.Database.MaxConns,
			fmt.Sprintf("вне диапазона [%d, %d]", connsMin, connsMax)))
	}

	if !connTimeoutRange.contains(c.Database.ConnTimeout) {
		errs = append(errs, fieldError("database.conn_timeout", c.Database.ConnTimeout,
			fmt.Sprintf("вне диапазона [%s, %s]", connTimeoutRange.min, connTimeoutRange.max)))
	}

	if _, err := parseLevel(c.Logger.Level.String()); err != nil {
		errs = append(errs, fieldError("logging.level", c.Logger.Level, "допустимые значения: debug, info, warn, error"))
	}

	if c.Logger.Format != FormatJSON && c.Logger.Format != FormatText {
		errs = append(errs, fieldError("logging.format", c.Logger.Format,
			"допустимые значения: "+FormatJSON+", "+FormatText))
	}

	if c.Speech.Provider != ProviderMock && c.Speech.Provider != ProviderWhisper {
		errs = append(errs, fieldError("speech.provider", c.Speech.Provider,
			"допустимые значения: "+ProviderMock+", "+ProviderWhisper))
	}

	if c.LLM.Provider != ProviderMock && c.LLM.Provider != ProviderLlamaCpp {
		errs = append(errs, fieldError("llm.provider", c.LLM.Provider,
			"допустимые значения: "+ProviderMock+", "+ProviderLlamaCpp))
	}

	if err := validateClientEndpoint("speech", c.Speech.Provider, c.Speech.BaseURL, c.Speech.Model); err != nil {
		errs = append(errs, err)
	}

	if err := validateClientEndpoint("llm", c.LLM.Provider, c.LLM.BaseURL, c.LLM.Model); err != nil {
		errs = append(errs, err)
	}

	if c.LLM.Temperature < temperatureMin || c.LLM.Temperature > temperatureMax {
		errs = append(errs, fieldError("llm.temperature", c.LLM.Temperature,
			fmt.Sprintf("вне диапазона [%g, %g]", temperatureMin, temperatureMax)))
	}

	if c.LLM.MaxTokens < maxTokensMin || c.LLM.MaxTokens > maxTokensMax {
		errs = append(errs, fieldError("llm.max_tokens", c.LLM.MaxTokens,
			fmt.Sprintf("вне диапазона [%d, %d]", maxTokensMin, maxTokensMax)))
	}

	if c.LLM.ContextTokens < contextTokensMin || c.LLM.ContextTokens > contextTokensMax {
		errs = append(errs, fieldError("llm.context_tokens", c.LLM.ContextTokens,
			fmt.Sprintf("вне диапазона [%d, %d]", contextTokensMin, contextTokensMax)))
	} else if c.LLM.ContextTokens <= c.LLM.MaxTokens+contextTokensReserve {
		errs = append(errs, fieldError("llm.context_tokens", c.LLM.ContextTokens,
			fmt.Sprintf("должен быть больше llm.max_tokens+%d (%d)", contextTokensReserve, c.LLM.MaxTokens+contextTokensReserve)))
	}

	if !clientTimeoutRange.contains(c.Speech.Timeout) {
		errs = append(errs, fieldError("speech.timeout", c.Speech.Timeout,
			fmt.Sprintf("вне диапазона [%s, %s]", clientTimeoutRange.min, clientTimeoutRange.max)))
	}

	if !clientTimeoutRange.contains(c.LLM.Timeout) {
		errs = append(errs, fieldError("llm.timeout", c.LLM.Timeout,
			fmt.Sprintf("вне диапазона [%s, %s]", clientTimeoutRange.min, clientTimeoutRange.max)))
	}

	if c.Worker.Concurrency < workersMin || c.Worker.Concurrency > workersMax {
		errs = append(errs, fieldError("worker.concurrency", c.Worker.Concurrency,
			fmt.Sprintf("вне диапазона [%d, %d]", workersMin, workersMax)))
	}

	if c.Worker.QueueSize < queueMin || c.Worker.QueueSize > queueMax {
		errs = append(errs, fieldError("worker.queue_size", c.Worker.QueueSize,
			fmt.Sprintf("вне диапазона [%d, %d]", queueMin, queueMax)))
	}

	if !taskTimeoutRange.contains(c.Worker.TaskTimeout) {
		errs = append(errs, fieldError("worker.task_timeout", c.Worker.TaskTimeout,
			fmt.Sprintf("вне диапазона [%s, %s]", taskTimeoutRange.min, taskTimeoutRange.max)))
	}

	if !pollIntervalRange.contains(c.Worker.PollInterval) {
		errs = append(errs, fieldError("worker.poll_interval", c.Worker.PollInterval,
			fmt.Sprintf("вне диапазона [%s, %s]", pollIntervalRange.min, pollIntervalRange.max)))
	}

	if !shutdownTimeoutRange.contains(c.ShutdownTimeout) {
		errs = append(errs, fieldError("shutdown_timeout", c.ShutdownTimeout,
			fmt.Sprintf("вне диапазона [%s, %s]", shutdownTimeoutRange.min, shutdownTimeoutRange.max)))
	}

	if c.MaxFileSize < maxFileSizeMin || c.MaxFileSize > maxFileSizeMax {
		errs = append(errs, fieldError("max_file_size", c.MaxFileSize,
			fmt.Sprintf("вне диапазона [%d, %d] байт", maxFileSizeMin, maxFileSizeMax)))
	}

	if err := validateExtensions(c.Service.AllowedExtensions); err != nil {
		errs = append(errs, err)
	}

	if c.Service.ListLimit < listLimitMin || c.Service.ListLimit > listLimitMax {
		errs = append(errs, fieldError("service.list_limit", c.Service.ListLimit,
			fmt.Sprintf("вне диапазона [%d, %d]", listLimitMin, listLimitMax)))
	}

	if c.Service.SearchLimit < searchLimitMin || c.Service.SearchLimit > searchLimitMax {
		errs = append(errs, fieldError("service.search_limit", c.Service.SearchLimit,
			fmt.Sprintf("вне диапазона [%d, %d]", searchLimitMin, searchLimitMax)))
	}

	return errors.Join(errs...)
}

// validateExtensions проверяет, что список расширений не пуст и без дублей.
//
// Пустой список сделал бы load невозможным, дубли — повод удивиться,
// откуда в конфиге две одинаковые строки.
func validateExtensions(extensions []string) error {
	if len(extensions) == 0 {
		return fieldError("service.allowed_extensions", extensions, "список пуст")
	}

	seen := make(map[string]struct{}, len(extensions))
	for _, extension := range extensions {
		if !validExtension(extension) {
			return fieldError("service.allowed_extensions", extension,
				"расширение должно начинаться с точки и содержать символ, например .ogg")
		}
		if _, duplicate := seen[extension]; duplicate {
			return fieldError("service.allowed_extensions", extension, "расширение повторяется")
		}
		seen[extension] = struct{}{}
	}

	return nil
}

// validExtension сообщает, что расширение выглядит как ".ogg": точка и хотя бы
// один осмысленный символ после неё. Точки подряд и значения вроде "-"
// отсекаются, чтобы опечатка в конфиге не делала load непредсказуемым.
func validExtension(extension string) bool {
	if len(extension) < 2 || !strings.HasPrefix(extension, ".") {
		return false
	}

	return strings.Trim(extension[1:], ".-_") != ""
}

// validateClientEndpoint проверяет адрес и модель внешнего клиента.
//
// Для mock они не обязательны, но если заданы — должны быть корректны:
// опечатка в base_url должна всплыть сразу, а не при первом запросе.
func validateClientEndpoint(prefix, provider, baseURL, model string) error {
	if baseURL == "" {
		if provider == ProviderMock {
			return nil
		}
		return fieldError(prefix+".base_url", baseURL, "не задан")
	}

	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return fieldError(prefix+".base_url", baseURL, "ожидается URL вида http://host:port/v1")
	}

	if model == "" && provider != ProviderMock {
		return fieldError(prefix+".model", model, "не задан")
	}

	return nil
}

// validateDSN проверяет форму строки подключения.
//
// В сообщение попадает только отредактированная версия: пароль не должен
// оказаться в логах даже из-за опечатки в схеме.
func validateDSN(dsn string) error {
	parsed, err := url.Parse(dsn)
	if err != nil || (parsed.Scheme != "postgres" && parsed.Scheme != "postgresql") || parsed.Host == "" {
		return fieldError("database.dsn", redactDSN(dsn),
			"ожидается DSN вида postgres://user:pass@host:port/db")
	}
	return nil
}
