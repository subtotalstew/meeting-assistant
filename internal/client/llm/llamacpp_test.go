package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/subtotalstew/meeting-assistant/internal/client"
)

// chatServer — тестовый llama-server: считает запросы и отдаёт заданный текст.
type chatServer struct {
	*httptest.Server
	mu       sync.Mutex
	requests []chatRequest
}

func newChatServer(t *testing.T, reply func(chatRequest) (int, string)) *chatServer {
	t.Helper()

	cs := &chatServer{}
	cs.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("чтение тела запроса: %v", err)
			w.WriteHeader(http.StatusInternalServerError)
			return
		}

		var req chatRequest
		if err := json.Unmarshal(body, &req); err != nil {
			t.Errorf("разбор запроса: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		cs.mu.Lock()
		cs.requests = append(cs.requests, req)
		cs.mu.Unlock()

		status, content := reply(req)
		if status != http.StatusOK {
			w.WriteHeader(status)
			_, _ = io.WriteString(w, "ошибка сервера")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []map[string]any{{
				"message":       map[string]string{"role": "assistant", "content": content},
				"finish_reason": "stop",
			}},
		})
	}))
	t.Cleanup(cs.Close)

	return cs
}

func (cs *chatServer) count() int {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return len(cs.requests)
}

func (cs *chatServer) last() chatRequest {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	return cs.requests[len(cs.requests)-1]
}

func newTestClient(url string, contextTokens int) *LlamaCpp {
	return NewLlamaCpp(LlamaCppConfig{
		BaseURL:       url,
		Model:         "qwen3-coder",
		Language:      "ru",
		Temperature:   0.2,
		MaxTokens:     256,
		ContextTokens: contextTokens,
		Timeout:       2 * time.Second,
	})
}

func TestLlamaCppSummarize(t *testing.T) {
	server := newChatServer(t, func(chatRequest) (int, string) {
		return http.StatusOK, "## Итоги\n- релиз в пятницу"
	})

	clientUnderTest := newTestClient(server.URL, 8000)

	result, err := clientUnderTest.Summarize(context.Background(), SummaryRequest{
		MeetingTitle: "Итоги спринта",
		Transcript:   "Договорились выпустить релиз в пятницу. Мария подготовит инструкцию.",
	})
	if err != nil {
		t.Fatalf("Summarize() вернул ошибку: %v", err)
	}

	if result.Text != "## Итоги\n- релиз в пятницу" {
		t.Errorf("Text = %q", result.Text)
	}
	if result.Provider != "llamacpp/qwen3-coder" {
		t.Errorf("Provider = %q", result.Provider)
	}

	if got := server.count(); got != 1 {
		t.Fatalf("запросов = %d, ожидался 1", got)
	}

	req := server.last()
	if req.Model != "qwen3-coder" {
		t.Errorf("model = %q", req.Model)
	}
	if req.Temperature != 0.2 || req.MaxTokens != 256 {
		t.Errorf("temperature/max_tokens = %v/%d", req.Temperature, req.MaxTokens)
	}
	if req.Stream {
		t.Error("stream = true, ожидалось false")
	}
	if len(req.Messages) != 2 {
		t.Fatalf("messages = %d, ожидалось 2", len(req.Messages))
	}
	if req.Messages[0].Role != "system" || req.Messages[1].Role != "user" {
		t.Errorf("роли сообщений: %+v", req.Messages)
	}
	if !strings.Contains(req.Messages[1].Content, "Итоги спринта") {
		t.Errorf("в запросе нет названия встречи: %q", req.Messages[1].Content)
	}
	if !strings.Contains(req.Messages[1].Content, "релиз в пятницу") {
		t.Errorf("в запросе нет транскрипции: %q", req.Messages[1].Content)
	}
}

func TestLlamaCppEmptyTranscriptMakesNoRequest(t *testing.T) {
	server := newChatServer(t, func(chatRequest) (int, string) {
		return http.StatusOK, "не должно вызываться"
	})

	_, err := newTestClient(server.URL, 8000).Summarize(context.Background(), SummaryRequest{
		Transcript: "   ",
	})
	if !errors.Is(err, client.ErrInvalidRequest) {
		t.Fatalf("ожидалась ErrInvalidRequest, получено: %v", err)
	}
	if server.count() != 0 {
		t.Errorf("запросов = %d, ожидалось 0", server.count())
	}
}

// Длинная транскрипция должна сжиматься по частям, а не отправляться целиком.
func TestLlamaCppLongTranscriptIsChunked(t *testing.T) {
	server := newChatServer(t, func(req chatRequest) (int, string) {
		if strings.Contains(req.Messages[0].Content, "протокол") {
			return http.StatusOK, "## Итоги\n- сжато"
		}
		return http.StatusOK, "заметка"
	})

	// Контекст маленький: один фрагмент — примерно 240 символов.
	clientUnderTest := newTestClient(server.URL, 1500)

	paragraph := strings.Repeat("Обсудили задачу и назначили ответственного. ", 8)
	transcript := strings.Join([]string{paragraph, paragraph, paragraph, paragraph}, "\n\n")

	result, err := clientUnderTest.Summarize(context.Background(), SummaryRequest{
		MeetingTitle: "Длинная встреча",
		Transcript:   transcript,
	})
	if err != nil {
		t.Fatalf("Summarize() вернул ошибку: %v", err)
	}
	if result.Text != "## Итоги\n- сжато" {
		t.Errorf("Text = %q", result.Text)
	}

	if got := server.count(); got < 2 {
		t.Fatalf("запросов = %d, ожидалось несколько", got)
	}
	if last := server.last(); !strings.Contains(last.Messages[0].Content, "протокол") {
		t.Errorf("последний запрос не финальный протокол: %q", last.Messages[0].Content)
	}
}

func TestLlamaCppEmptyContentIsRejected(t *testing.T) {
	server := newChatServer(t, func(chatRequest) (int, string) {
		return http.StatusOK, "   "
	})

	_, err := newTestClient(server.URL, 8000).Summarize(context.Background(), SummaryRequest{
		Transcript: "текст встречи",
	})
	if !errors.Is(err, client.ErrRejected) {
		t.Fatalf("ожидалась ErrRejected, получено: %v", err)
	}
}

func TestLlamaCppRejectedStatus(t *testing.T) {
	server := newChatServer(t, func(chatRequest) (int, string) {
		return http.StatusNotFound, ""
	})

	_, err := newTestClient(server.URL, 8000).Summarize(context.Background(), SummaryRequest{
		Transcript: "текст встречи",
	})
	if !errors.Is(err, client.ErrRejected) {
		t.Fatalf("ожидалась ErrRejected, получено: %v", err)
	}
}

func TestLlamaCppAnswerKeepsContextEnds(t *testing.T) {
	server := newChatServer(t, func(chatRequest) (int, string) {
		return http.StatusOK, "ответ по материалам"
	})

	// Бюджет данных — 64 токена (около 128 символов).
	clientUnderTest := newTestClient(server.URL, 1500)
	filler := strings.Repeat("середина ", 400)
	materials := "НАЧАЛО " + filler + " КОНЕЦ"

	result, err := clientUnderTest.Answer(context.Background(), AnswerRequest{
		Question: "Какие решения приняты?",
		Context:  materials,
	})
	if err != nil {
		t.Fatalf("Answer() вернул ошибку: %v", err)
	}
	if result.Text != "ответ по материалам" {
		t.Errorf("Text = %q", result.Text)
	}

	sent := server.last().Messages[1].Content
	if !strings.Contains(sent, "НАЧАЛО") || !strings.Contains(sent, "КОНЕЦ") {
		t.Errorf("при обрезке потерялись начало или конец: %q", sent)
	}
	if len([]rune(sent)) > 400 {
		t.Errorf("контекст не обрезан: %d символов", len([]rune(sent)))
	}
}

func TestLlamaCppAnswerInvalid(t *testing.T) {
	server := newChatServer(t, func(chatRequest) (int, string) {
		return http.StatusOK, "не должно вызываться"
	})

	_, err := newTestClient(server.URL, 8000).Answer(context.Background(), AnswerRequest{
		Question: "",
		Context:  "материалы",
	})
	if !errors.Is(err, client.ErrInvalidRequest) {
		t.Fatalf("ожидалась ErrInvalidRequest, получено: %v", err)
	}
	if server.count() != 0 {
		t.Errorf("запросов = %d, ожидалось 0", server.count())
	}
}

func TestLlamaCppTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	t.Cleanup(server.Close)

	clientUnderTest := NewLlamaCpp(LlamaCppConfig{
		BaseURL:       server.URL,
		Model:         "qwen3-coder",
		MaxTokens:     256,
		ContextTokens: 8000,
		Timeout:       20 * time.Millisecond,
	})

	_, err := clientUnderTest.Answer(context.Background(), AnswerRequest{
		Question: "вопрос",
		Context:  "материалы",
	})
	if !errors.Is(err, client.ErrTimeout) {
		t.Fatalf("ожидалась ErrTimeout, получено: %v", err)
	}
}

func TestLlamaCppProviderWithoutModel(t *testing.T) {
	if got := NewLlamaCpp(LlamaCppConfig{BaseURL: "http://localhost"}).Provider(); got != "llamacpp" {
		t.Errorf("Provider() = %q", got)
	}
}
