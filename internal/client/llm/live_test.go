package llm

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Живой тест против настоящего llama-server. Без переменной окружения
// LOCAL_LLM_URL он пропускается, поэтому CI и обычный `go test ./...`
// не зависят от запущенной модели.
//
//	$env:LOCAL_LLM_URL = "http://127.0.0.1:8080/v1"
//	$env:LOCAL_LLM_MODEL = "qwen3-coder"
//	go test ./internal/client/llm -run Live -v
func TestLiveLlamaCpp(t *testing.T) {
	url := os.Getenv("LOCAL_LLM_URL")
	if url == "" {
		t.Skip("LOCAL_LLM_URL не задан — живой тест пропущен")
	}

	model := os.Getenv("LOCAL_LLM_MODEL")
	if model == "" {
		model = "qwen3-coder"
	}

	clientUnderTest := NewLlamaCpp(LlamaCppConfig{
		BaseURL:       url,
		Model:         model,
		Language:      "ru",
		Temperature:   0.2,
		MaxTokens:     512,
		ContextTokens: 8000,
		Timeout:       5 * time.Minute,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	started := time.Now()
	result, err := clientUnderTest.Summarize(ctx, SummaryRequest{
		MeetingTitle: "Итоги спринта",
		Transcript: `Коллеги, начнём встречу. Обсуждаем итоги спринта и планы на следующую неделю.
Интеграция с сервисом распознавания речи готова, осталось закрыть тесты на отмену по таймауту.
Договорились, что релиз выйдет в пятницу, до среды нужно завершить код-ревью.
Мария подготовит инструкцию для новых сотрудников и выложит её в общую базу знаний.
По рискам: если внешний сервис недоступен, обработка уходит в статус failed, и задачу можно перезапустить командой retry.
Вопрос по бюджету переносим на следующую встречу, нужны данные от финансового отдела.
Следующая встреча в четверг в одиннадцать, повестку пришлёт Сергей.`,
	})
	if err != nil {
		t.Fatalf("Summarize() вернул ошибку: %v", err)
	}

	t.Logf("провайдер: %s, время: %s", result.Provider, time.Since(started).Round(time.Millisecond))
	t.Logf("выжимка:\n%s", result.Text)

	for _, marker := range []string{"Итоги", "Решения", "Задачи"} {
		if !strings.Contains(result.Text, marker) {
			t.Errorf("в выжимке нет раздела %q", marker)
		}
	}

	answer, err := clientUnderTest.Answer(ctx, AnswerRequest{
		Question: "Когда выйдет релиз?",
		Context:  "Транскрипция встречи:\n" + result.Text,
	})
	if err != nil {
		t.Fatalf("Answer() вернул ошибку: %v", err)
	}
	t.Logf("ответ: %s", answer.Text)
	if !strings.Contains(strings.ToLower(answer.Text), "пятниц") {
		t.Errorf("в ответе нет дня релиза: %q", answer.Text)
	}
}
