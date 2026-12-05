package speech

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// Живой тест против настоящего ASR. Без LOCAL_WHISPER_URL и LOCAL_AUDIO
// он пропускается, поэтому обычный `go test ./...` не зависит от контейнера.
//
//	$env:LOCAL_WHISPER_URL = "http://127.0.0.1:8000/v1"
//	$env:LOCAL_AUDIO = ".\\test-meeting-ru.wav"
//	go test ./internal/client/speech -run Live -v
func TestLiveWhisper(t *testing.T) {
	url := os.Getenv("LOCAL_WHISPER_URL")
	audio := os.Getenv("LOCAL_AUDIO")
	if url == "" || audio == "" {
		t.Skip("LOCAL_WHISPER_URL или LOCAL_AUDIO не заданы — живой тест пропущен")
	}

	model := os.Getenv("LOCAL_WHISPER_MODEL")
	if model == "" {
		model = "Systran/faster-whisper-large-v3"
	}

	clientUnderTest := NewWhisper(WhisperConfig{
		BaseURL:  url,
		Model:    model,
		Language: "ru",
		Timeout:  10 * time.Minute,
	})

	started := time.Now()
	result, err := clientUnderTest.Transcribe(context.Background(), Request{Path: audio})
	if err != nil {
		t.Fatalf("Transcribe() вернул ошибку: %v", err)
	}

	t.Logf("провайдер: %s, язык: %s, время: %s", result.Provider, result.Language, time.Since(started).Round(time.Millisecond))
	t.Logf("транскрипция: %s", result.Text)

	if result.Language != "ru" {
		t.Errorf("Language = %q, ожидался ru", result.Language)
	}
	for _, word := range []string{"релиз", "пятниц"} {
		if !strings.Contains(strings.ToLower(result.Text), word) {
			t.Errorf("в транскрипции нет слова %q", word)
		}
	}
}
