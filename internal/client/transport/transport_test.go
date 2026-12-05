package transport

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/subtotalstew/meeting-assistant/internal/client"
)

// newRequest собирает запрос к тестовому серверу.
func newRequest(t *testing.T, url string) *http.Request {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, url, bytes.NewReader([]byte(`{"ping":true}`)))
	if err != nil {
		t.Fatalf("подготовка запроса: %v", err)
	}
	return req
}

func TestDoStatuses(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusBadRequest, client.ErrRejected},
		{http.StatusUnauthorized, client.ErrRejected},
		{http.StatusForbidden, client.ErrRejected},
		{http.StatusNotFound, client.ErrRejected},
		{http.StatusRequestEntityTooLarge, client.ErrRejected},
		{http.StatusUnprocessableEntity, client.ErrRejected},
		{http.StatusTooManyRequests, client.ErrRejected},
		{http.StatusInternalServerError, client.ErrUnavailable},
		{http.StatusBadGateway, client.ErrUnavailable},
		{http.StatusServiceUnavailable, client.ErrUnavailable},
		{http.StatusTeapot, client.ErrUnavailable},
	}

	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, "подробности отказа")
			}))
			defer server.Close()

			_, err := Do(context.Background(), server.Client(), "test", "op", newRequest(t, server.URL))
			if !errors.Is(err, tc.want) {
				t.Fatalf("ожидалась ошибка %v, получено: %v", tc.want, err)
			}
			if !strings.Contains(err.Error(), "подробности отказа") {
				t.Errorf("тело ответа потерялось: %v", err)
			}
		})
	}
}

func TestDoSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"ok":true}`)
	}))
	defer server.Close()

	resp, err := Do(context.Background(), server.Client(), "test", "op", newRequest(t, server.URL))
	if err != nil {
		t.Fatalf("Do() вернул ошибку: %v", err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Errorf("StatusCode = %d, ожидался 200", resp.StatusCode)
	}
}

func TestDoConnectionRefused(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := server.URL
	server.Close()

	_, err := Do(context.Background(), http.DefaultClient, "test", "op", newRequest(t, url))
	if !errors.Is(err, client.ErrUnavailable) {
		t.Fatalf("ожидалась ErrUnavailable, получено: %v", err)
	}
}

func TestDoTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	defer server.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()

	_, err := Do(ctx, server.Client(), "test", "op", newRequest(t, server.URL))
	if !errors.Is(err, client.ErrTimeout) {
		t.Fatalf("ожидалась ErrTimeout, получено: %v", err)
	}
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("причина таймаута потерялась: %v", err)
	}
}

func TestDoCanceled(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	defer server.Close()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := Do(ctx, server.Client(), "test", "op", newRequest(t, server.URL))
	if !errors.Is(err, client.ErrTimeout) {
		t.Fatalf("ожидалась ErrTimeout, получено: %v", err)
	}
	if !errors.Is(err, context.Canceled) {
		t.Errorf("отмена потерялась в Unwrap: %v", err)
	}
}

func TestDoNilRequest(t *testing.T) {
	_, err := Do(context.Background(), http.DefaultClient, "test", "op", nil)
	if !errors.Is(err, client.ErrInvalidRequest) {
		t.Fatalf("ожидалась ErrInvalidRequest, получено: %v", err)
	}
}

// Тело ошибки не должно раздувать сообщение: в логах нужен короткий ответ.
func TestDoLimitsErrorBody(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = io.WriteString(w, strings.Repeat("x", maxErrorBody*2)+"ХВОСТ")
	}))
	defer server.Close()

	_, err := Do(context.Background(), server.Client(), "test", "op", newRequest(t, server.URL))
	if !errors.Is(err, client.ErrRejected) {
		t.Fatalf("ожидалась ErrRejected, получено: %v", err)
	}
	if strings.Contains(err.Error(), "ХВОСТ") {
		t.Errorf("хвост тела ошибки попал в сообщение: %v", err)
	}
}

func TestDecodeJSON(t *testing.T) {
	resp := &http.Response{
		Body: io.NopCloser(strings.NewReader(`{"text":"привет"}`)),
	}

	var got struct {
		Text string `json:"text"`
	}
	if err := DecodeJSON(resp, &got); err != nil {
		t.Fatalf("DecodeJSON() вернул ошибку: %v", err)
	}
	if got.Text != "привет" {
		t.Errorf("Text = %q, ожидался %q", got.Text, "привет")
	}
}

func TestDecodeJSONInvalid(t *testing.T) {
	resp := &http.Response{Body: io.NopCloser(strings.NewReader(`{`))}

	var got map[string]any
	if err := DecodeJSON(resp, &got); err == nil {
		t.Fatal("ожидалась ошибка разбора JSON")
	}
}

func TestDecodeJSONTooLarge(t *testing.T) {
	resp := &http.Response{
		Body: io.NopCloser(io.LimitReader(strings.NewReader(strings.Repeat("x", maxSuccessBody+2)), maxSuccessBody+2)),
	}

	var got map[string]any
	err := DecodeJSON(resp, &got)
	if !errors.Is(err, ErrBodyTooLarge) {
		t.Fatalf("ожидалась ErrBodyTooLarge, получено: %v", err)
	}
}
