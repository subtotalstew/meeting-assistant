// Package transport содержит общий HTTP-слой внешних клиентов.
//
// Speech- и LLM-клиенты отличаются только форматом запроса и разбором ответа.
// Всё, что связано с сетью, таймаутами и статусами, живёт здесь: одна таблица
// соответствия «событие → вид ошибки» вместо двух почти одинаковых копий.
package transport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/subtotalstew/meeting-assistant/internal/client"
)

const (
	// maxErrorBody — сколько тела ошибки показываем пользователю.
	// Больше не нужно: там обычно одно предложение от сервиса.
	maxErrorBody = 4 << 10
	// maxSuccessBody — предел успешного ответа. Транскрипция часа встречи
	// укладывается с большим запасом, а бесконечный поток в память не читаем.
	maxSuccessBody = 8 << 20
)

// ErrBodyTooLarge возвращается, когда успешный ответ превысил допустимый размер.
var ErrBodyTooLarge = errors.New("ответ сервиса больше допустимого размера")

// Do выполняет запрос и переводит сетевые сбои и HTTP-статусы в ошибки client.Error.
//
// Успешный ответ возвращается как есть: тело закрывает вызывающий после разбора.
// Ответ с ошибкой читается и закрывается здесь — вызывающему он уже не нужен.
func Do(ctx context.Context, hc *http.Client, provider, op string, req *http.Request) (*http.Response, error) {
	if req == nil {
		return nil, client.New(provider, op, client.ErrInvalidRequest, errors.New("пустой HTTP-запрос"))
	}

	resp, err := hc.Do(req.WithContext(ctx))
	if err != nil {
		return nil, client.New(provider, op, requestErrorKind(ctx, err), err)
	}

	if resp.StatusCode >= http.StatusOK && resp.StatusCode < http.StatusMultipleChoices {
		return resp, nil
	}

	defer func() { _ = resp.Body.Close() }()

	body, readErr := io.ReadAll(io.LimitReader(resp.Body, maxErrorBody))
	detail := strings.TrimSpace(string(body))

	cause := fmt.Errorf("HTTP %d %s", resp.StatusCode, http.StatusText(resp.StatusCode))
	if detail != "" {
		cause = fmt.Errorf("%w: %s", cause, detail)
	}
	if readErr != nil {
		cause = fmt.Errorf("%w (тело ответа прочитано не полностью: %v)", cause, readErr)
	}

	return nil, client.New(provider, op, statusKind(resp.StatusCode), cause)
}

// DecodeJSON читает успешный ответ в dst, закрывая тело.
//
// Битый или слишком большой ответ — это недоступность сервиса, а не отказ:
// повторить запрос имеет смысл. Вид ошибки выставляет вызывающий.
func DecodeJSON(resp *http.Response, dst any) error {
	defer func() { _ = resp.Body.Close() }()

	data, err := io.ReadAll(io.LimitReader(resp.Body, maxSuccessBody+1))
	if err != nil {
		return fmt.Errorf("чтение ответа: %w", err)
	}
	if len(data) > maxSuccessBody {
		return fmt.Errorf("%w: больше %d байт", ErrBodyTooLarge, maxSuccessBody)
	}

	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("разбор JSON: %w", err)
	}

	return nil
}

// requestErrorKind различает таймаут, отмену и недоступность.
//
// Отмена пользователем (Ctrl+C) тоже считается таймаутом: для слоя сервиса
// это «результата нет, задачу можно вернуть в очередь», а причина сохраняется
// в Unwrap и видна в логах.
func requestErrorKind(ctx context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, context.Canceled) ||
		errors.Is(ctx.Err(), context.DeadlineExceeded) ||
		errors.Is(ctx.Err(), context.Canceled) {
		return client.ErrTimeout
	}
	return client.ErrUnavailable
}

// statusKind переводит HTTP-статус в вид ошибки.
//
// Отказы (4xx) повторять бессмысленно: неверная модель, формат или лимит сами
// не исправятся. 5xx и неожиданные статусы — недоступность сервиса.
func statusKind(status int) error {
	switch status {
	case http.StatusBadRequest,
		http.StatusUnauthorized,
		http.StatusForbidden,
		http.StatusNotFound,
		http.StatusRequestEntityTooLarge,
		http.StatusUnprocessableEntity,
		http.StatusTooManyRequests:
		return client.ErrRejected
	default:
		return client.ErrUnavailable
	}
}
