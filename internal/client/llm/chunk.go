package llm

import (
	"strings"
	"unicode/utf8"
)

// minChunkTokens — нижняя граница бюджета фрагмента.
//
// Ниже неё нарезка теряет смысл: в кусок не помещается даже абзац, а число
// запросов растёт быстрее, чем уменьшается контекст.
const minChunkTokens = 64

// estimateTokens грубо оценивает число токенов.
//
// Для русского BPE один токен — это примерно два символа, поэтому делим руны
// на два. Оценка нарочно завышена: лучше отправить лишний чанк, чем получить
// ошибку переполнения контекста на сервере.
func estimateTokens(text string) int {
	runes := utf8.RuneCountInString(text)
	if runes == 0 {
		return 0
	}
	return (runes + 1) / 2
}

// splitText режет текст на фрагменты не больше limit токенов.
//
// Порядок дробления: абзацы, предложения, затем жёсткая нарезка по рунам.
// Маленькие куски склеиваются обратно, чтобы не делать десятки запросов.
func splitText(text string, limit int) []string {
	if limit < minChunkTokens {
		limit = minChunkTokens
	}

	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	if estimateTokens(text) <= limit {
		return []string{text}
	}

	var pieces []string
	for _, paragraph := range strings.Split(text, "\n\n") {
		paragraph = strings.TrimSpace(paragraph)
		if paragraph == "" {
			continue
		}
		if estimateTokens(paragraph) <= limit {
			pieces = append(pieces, paragraph)
			continue
		}
		pieces = append(pieces, splitParagraph(paragraph, limit)...)
	}

	return mergePieces(pieces, limit)
}

// splitParagraph делит абзац по предложениям, а слишком длинные предложения —
// жёстко по рунам.
func splitParagraph(text string, limit int) []string {
	var pieces []string
	var current strings.Builder

	flush := func() {
		if piece := strings.TrimSpace(current.String()); piece != "" {
			pieces = append(pieces, piece)
		}
		current.Reset()
	}

	for _, sentence := range splitSentences(text) {
		sentence = strings.TrimSpace(sentence)
		if sentence == "" {
			continue
		}
		if estimateTokens(sentence) > limit {
			flush()
			pieces = append(pieces, hardSplit(sentence, limit)...)
			continue
		}
		if estimateTokens(current.String())+estimateTokens(sentence) > limit {
			flush()
		}
		if current.Len() > 0 {
			current.WriteString(" ")
		}
		current.WriteString(sentence)
	}
	flush()

	return pieces
}

// hardSplit режет строку на куски не больше limit токенов.
func hardSplit(text string, limit int) []string {
	maxRunes := limit * 2
	if maxRunes <= 0 {
		maxRunes = minChunkTokens * 2
	}

	runes := []rune(text)
	var pieces []string
	for len(runes) > 0 {
		n := maxRunes
		if n > len(runes) {
			n = len(runes)
		}
		if piece := strings.TrimSpace(string(runes[:n])); piece != "" {
			pieces = append(pieces, piece)
		}
		runes = runes[n:]
	}
	return pieces
}

// mergePieces склеивает соседние куски, пока они помещаются в бюджет.
func mergePieces(pieces []string, limit int) []string {
	var merged []string
	var current strings.Builder

	for _, piece := range pieces {
		piece = strings.TrimSpace(piece)
		if piece == "" {
			continue
		}
		if current.Len() == 0 {
			current.WriteString(piece)
			continue
		}
		if estimateTokens(current.String())+estimateTokens(piece)+1 <= limit {
			current.WriteString("\n\n")
			current.WriteString(piece)
			continue
		}
		merged = append(merged, current.String())
		current.Reset()
		current.WriteString(piece)
	}

	if current.Len() > 0 {
		merged = append(merged, current.String())
	}

	return merged
}

// clipMiddle сокращает текст до бюджета, сохраняя начало и конец.
//
// Начало задаёт контекст, конец обычно содержит решения и договорённости —
// именно их терять при обрезке нельзя.
func clipMiddle(text string, limitTokens int) string {
	text = strings.TrimSpace(text)
	if limitTokens <= 0 {
		return ""
	}
	if estimateTokens(text) <= limitTokens {
		return text
	}

	// Оставляем запас на разделитель и многоточие.
	limit := limitTokens*2 - 8
	if limit < 16 {
		limit = 16
	}

	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}

	head := limit * 2 / 3
	tail := limit - head

	return string(runes[:head]) + "\n…\n" + string(runes[len(runes)-tail:])
}
