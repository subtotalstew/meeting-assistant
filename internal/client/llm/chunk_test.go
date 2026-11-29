package llm

import (
	"strings"
	"testing"
)

func TestEstimateTokens(t *testing.T) {
	cases := []struct {
		text string
		want int
	}{
		{"", 0},
		{"а", 1},
		{"аб", 1},
		{"абв", 2},
	}

	for _, tc := range cases {
		if got := estimateTokens(tc.text); got != tc.want {
			t.Errorf("estimateTokens(%q) = %d, ожидалось %d", tc.text, got, tc.want)
		}
	}
}

func TestSplitTextKeepsBudget(t *testing.T) {
	text := strings.Repeat("Первое предложение встречи. Второе предложение встречи.\n\n", 20)

	const limit = 80
	pieces := splitText(text, limit)

	if len(pieces) < 2 {
		t.Fatalf("кусков = %d, ожидалось несколько", len(pieces))
	}

	var joined strings.Builder
	for _, piece := range pieces {
		if tokens := estimateTokens(piece); tokens > limit {
			t.Errorf("кусок на %d токенов больше бюджета %d", tokens, limit)
		}
		joined.WriteString(piece)
		joined.WriteString("\n")
	}

	// Ни один фрагмент не должен потеряться: сравнение по числу слов устойчиво
	// к пробелам и переводам строк, которые меняются при склейке.
	if got, want := len(strings.Fields(joined.String())), len(strings.Fields(text)); got != want {
		t.Errorf("слов после нарезки = %d, было %d", got, want)
	}
}

func TestSplitTextHardSplit(t *testing.T) {
	text := strings.Repeat("а", 1000)

	pieces := splitText(text, 64)
	if len(pieces) < 2 {
		t.Fatalf("кусков = %d, ожидалось несколько", len(pieces))
	}
	for _, piece := range pieces {
		if tokens := estimateTokens(piece); tokens > 64 {
			t.Errorf("кусок на %d токенов больше бюджета", tokens)
		}
	}
}

func TestClipMiddle(t *testing.T) {
	short := "короткий текст"
	if got := clipMiddle(short, 100); got != short {
		t.Errorf("короткий текст изменился: %q", got)
	}

	long := "НАЧАЛО " + strings.Repeat("середина ", 100) + "КОНЕЦ"
	got := clipMiddle(long, 20)

	if !strings.HasPrefix(got, "НАЧАЛО") {
		t.Errorf("потеряно начало: %q", got)
	}
	if !strings.HasSuffix(got, "КОНЕЦ") {
		t.Errorf("потерян конец: %q", got)
	}
	if estimateTokens(got) > 20 {
		t.Errorf("результат на %d токенов больше бюджета", estimateTokens(got))
	}
}
