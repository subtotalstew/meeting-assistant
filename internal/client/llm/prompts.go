package llm

import (
	"fmt"
	"strings"
)

// responseLanguage переводит код языка в название для промпта.
func responseLanguage(language string) string {
	switch strings.ToLower(strings.TrimSpace(language)) {
	case "", "ru", "ru-ru":
		return "русском"
	case "en", "en-us", "en-gb":
		return "английском"
	default:
		return language
	}
}

// summarySystemPrompt задаёт формат протокола встречи.
func summarySystemPrompt(language string) string {
	return fmt.Sprintf(`Ты — ассистент, который составляет протокол встречи по транскрипции.
Пиши только на %s языке и только факты из текста. Ничего не выдумывай.
Формат ответа:
## Итоги
- ...
## Решения и договорённости
- ...
## Задачи
- [ ] кто — что — срок (если срок назван)
## Риски и открытые вопросы
- ...
Если данных для раздела нет — поставь «—».`, responseLanguage(language))
}

// summaryUserPrompt собирает пользовательское сообщение для выжимки.
func summaryUserPrompt(title, language, transcript string) string {
	var b strings.Builder
	if title != "" {
		fmt.Fprintf(&b, "Название встречи: %s\n", title)
	}
	fmt.Fprintf(&b, "Язык встречи: %s\n", language)
	b.WriteString("Транскрипция:\n")
	b.WriteString(transcript)
	return b.String()
}

// chunkSystemPrompt просит сжать один фрагмент длинной транскрипции.
func chunkSystemPrompt(language string) string {
	return fmt.Sprintf(`Ты помогаешь составить протокол длинной встречи.
По фрагменту транскрипции выпиши коротко только факты, имена, числа, решения и задачи.
Ничего не выдумывай и не добавляй выводов, которых нет в тексте.
Пиши на %s языке списком без заголовков.`, responseLanguage(language))
}

// chunkUserPrompt нумерует фрагмент, чтобы модель понимала его место.
func chunkUserPrompt(index, total int, title, fragment string) string {
	var b strings.Builder
	if title != "" {
		fmt.Fprintf(&b, "Встреча: %s\n", title)
	}
	fmt.Fprintf(&b, "Фрагмент %d из %d:\n", index, total)
	b.WriteString(fragment)
	return b.String()
}

// answerSystemPrompt ограничивает модель материалами встречи.
func answerSystemPrompt(language string) string {
	return fmt.Sprintf(`Отвечай только по материалам встречи и только на %s языке.
Если ответа в них нет — скажи это прямо.
Не выдумывай факты. Можешь коротко процитировать фразу из материалов.`, responseLanguage(language))
}

// answerUserPrompt объединяет вопрос и контекст.
func answerUserPrompt(question, contextText string) string {
	return "Вопрос: " + strings.TrimSpace(question) +
		"\n\nМатериалы встречи:\n" + contextText
}
