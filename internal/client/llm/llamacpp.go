package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/subtotalstew/meeting-assistant/internal/client"
	"github.com/subtotalstew/meeting-assistant/internal/client/transport"
)

// ProviderLlamaCpp — имя провайдера в конфигурации.
const ProviderLlamaCpp = "llamacpp"

// Значения по умолчанию, если конфигурация пришла с нулями.
const (
	defaultLlamaMaxTokens     = 1024
	defaultLlamaContextTokens = 60000
	defaultLlamaTimeout       = 10 * time.Minute
	// promptReserve — место под системный промпт и служебные поля.
	promptReserve = 1024
	// chunkOverhead — запас на заголовок фрагмента в пользовательском сообщении.
	chunkOverhead = 256
	// maxReduceRounds ограничивает сжатие заметок: дальше помогает только
	// уменьшение контекста, а не новые круги запросов.
	maxReduceRounds = 3
)

// LlamaCppConfig — параметры клиента llama-server.
type LlamaCppConfig struct {
	BaseURL       string
	Model         string
	Language      string
	Temperature   float64
	MaxTokens     int
	ContextTokens int
	Timeout       time.Duration
}

// LlamaCpp — клиент OpenAI-совместимого API llama.cpp.
//
// Один адаптер работает и с llama-server, и с Ollama, и с LM Studio: меняется
// только BaseURL. Протокол — POST /chat/completions с потоком, выключенным явно.
type LlamaCpp struct {
	baseURL       string
	model         string
	language      string
	temperature   float64
	maxTokens     int
	contextTokens int
	timeout       time.Duration
	httpClient    *http.Client
}

// NewLlamaCpp создаёт клиент llama-server.
func NewLlamaCpp(cfg LlamaCppConfig) *LlamaCpp {
	maxTokens := cfg.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultLlamaMaxTokens
	}
	contextTokens := cfg.ContextTokens
	if contextTokens <= 0 {
		contextTokens = defaultLlamaContextTokens
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultLlamaTimeout
	}

	return &LlamaCpp{
		baseURL:       strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		model:         strings.TrimSpace(cfg.Model),
		language:      strings.TrimSpace(cfg.Language),
		temperature:   cfg.Temperature,
		maxTokens:     maxTokens,
		contextTokens: contextTokens,
		timeout:       timeout,
		// Timeout задаёт context: один http.Client на клиент, без собственного
		// ограничения, иначе оно сработает раньше контекста и потеряет причину.
		httpClient: &http.Client{},
	}
}

// Provider возвращает имя провайдера вместе с моделью: по нему в базе видно,
// какая модель сделала выжимку.
func (c *LlamaCpp) Provider() string {
	if c.model == "" {
		return ProviderLlamaCpp
	}
	return ProviderLlamaCpp + "/" + c.model
}

// Summarize делает выжимку, сжимая длинную транскрипцию по частям.
func (c *LlamaCpp) Summarize(ctx context.Context, req SummaryRequest) (SummaryResult, error) {
	transcript := strings.TrimSpace(req.Transcript)
	if transcript == "" {
		return SummaryResult{}, client.New(c.Provider(), "summarize", client.ErrInvalidRequest,
			errors.New("пустая транскрипция"))
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	budget := c.dataBudget()

	language := c.languageFor(req.Language)

	data := transcript
	if estimateTokens(data) > budget {
		notes, err := c.collapse(ctx, req.MeetingTitle, transcript, budget, "summarize")
		if err != nil {
			return SummaryResult{}, err
		}
		data = clipMiddle(notes, budget)
	}

	text, err := c.complete(ctx, "summarize",
		summarySystemPrompt(language),
		summaryUserPrompt(req.MeetingTitle, language, data),
	)
	if err != nil {
		return SummaryResult{}, err
	}

	return SummaryResult{Text: text, Provider: c.Provider()}, nil
}

// Answer отвечает на вопрос по материалам встречи.
func (c *LlamaCpp) Answer(ctx context.Context, req AnswerRequest) (AnswerResult, error) {
	question := strings.TrimSpace(req.Question)
	contextText := strings.TrimSpace(req.Context)
	if question == "" || contextText == "" {
		return AnswerResult{}, client.New(c.Provider(), "answer", client.ErrInvalidRequest,
			errors.New("пустой вопрос или контекст"))
	}

	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()

	contextText = clipMiddle(contextText, c.dataBudget())

	text, err := c.complete(ctx, "answer",
		answerSystemPrompt(c.language),
		answerUserPrompt(question, contextText),
	)
	if err != nil {
		return AnswerResult{}, err
	}

	return AnswerResult{Text: text, Provider: c.Provider()}, nil
}

// languageFor берёт язык из запроса, иначе из конфигурации.
func (c *LlamaCpp) languageFor(requestLanguage string) string {
	if language := strings.TrimSpace(requestLanguage); language != "" {
		return language
	}
	return c.language
}

// promptBudget — сколько токенов остаётся на системный промпт и данные.
func (c *LlamaCpp) promptBudget() int {
	budget := c.contextTokens - c.maxTokens - promptReserve
	if budget < minChunkTokens {
		budget = minChunkTokens
	}
	return budget
}

// dataBudget — бюджет собственно текста: из промпта вычитается заголовок
// пользовательского сообщения. Нижняя граница не даёт уйти в ноль на
// маленьком контексте.
func (c *LlamaCpp) dataBudget() int {
	budget := c.promptBudget() - chunkOverhead
	if budget < minChunkTokens {
		budget = minChunkTokens
	}
	return budget
}

// collapse сжимает длинный текст в заметки, повторяя reduce при необходимости.
func (c *LlamaCpp) collapse(ctx context.Context, title, text string, budget int, op string) (string, error) {
	notes, err := c.summarizeChunks(ctx, title, text, budget, op)
	if err != nil {
		return "", err
	}

	for round := 0; round < maxReduceRounds && estimateTokens(notes) > budget; round++ {
		notes, err = c.summarizeChunks(ctx, title, notes, budget, op)
		if err != nil {
			return "", err
		}
	}

	return notes, nil
}

// summarizeChunks обрабатывает каждый фрагмент отдельным запросом.
//
// Запросы последовательные: llama-server запущен с --parallel 1, параллельность
// только создаст очередь и лишние таймауты.
func (c *LlamaCpp) summarizeChunks(ctx context.Context, title, text string, budget int, op string) (string, error) {
	chunks := splitText(text, budget)
	notes := make([]string, 0, len(chunks))

	for index, chunk := range chunks {
		note, err := c.complete(ctx, op,
			chunkSystemPrompt(c.language),
			chunkUserPrompt(index+1, len(chunks), title, chunk),
		)
		if err != nil {
			return "", err
		}
		notes = append(notes, note)
	}

	return strings.Join(notes, "\n\n"), nil
}

// chatMessage — одно сообщение OpenAI-совместимого чата.
type chatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

// chatRequest — тело запроса /chat/completions.
type chatRequest struct {
	Model       string        `json:"model"`
	Messages    []chatMessage `json:"messages"`
	Temperature float64       `json:"temperature"`
	MaxTokens   int           `json:"max_tokens"`
	Stream      bool          `json:"stream"`
}

// chatResponse — нужная часть ответа /chat/completions.
type chatResponse struct {
	Choices []struct {
		Message      chatMessage `json:"message"`
		FinishReason string      `json:"finish_reason"`
	} `json:"choices"`
	Error *struct {
		Message string `json:"message"`
	} `json:"error"`
}

// complete делает один запрос к модели и возвращает текст ответа.
func (c *LlamaCpp) complete(ctx context.Context, op, system, user string) (string, error) {
	payload, err := json.Marshal(chatRequest{
		Model: c.model,
		Messages: []chatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		Temperature: c.temperature,
		MaxTokens:   c.maxTokens,
		Stream:      false,
	})
	if err != nil {
		return "", client.New(c.Provider(), op, client.ErrInvalidRequest, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		c.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return "", client.New(c.Provider(), op, client.ErrInvalidRequest, err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	resp, err := transport.Do(ctx, c.httpClient, c.Provider(), op, req)
	if err != nil {
		return "", err
	}

	var out chatResponse
	if err := transport.DecodeJSON(resp, &out); err != nil {
		return "", client.New(c.Provider(), op, client.ErrUnavailable, err)
	}

	if out.Error != nil && strings.TrimSpace(out.Error.Message) != "" {
		return "", client.New(c.Provider(), op, client.ErrRejected,
			fmt.Errorf("сервис вернул ошибку: %s", out.Error.Message))
	}
	if len(out.Choices) == 0 {
		return "", client.New(c.Provider(), op, client.ErrRejected,
			errors.New("сервис вернул пустой список вариантов ответа"))
	}

	text := strings.TrimSpace(out.Choices[0].Message.Content)
	if text == "" {
		return "", client.New(c.Provider(), op, client.ErrRejected,
			errors.New("сервис вернул пустой ответ"))
	}

	return text, nil
}
