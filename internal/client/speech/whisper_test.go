package speech

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/subtotalstew/meeting-assistant/internal/client"
)

// formCapture — разобранная multipart-форма тестового сервера.
type formCapture struct {
	Model          string
	Language       string
	ResponseFormat string
	Temperature    string
	FileName       string
	ContentType    string
	Content        string
}

type transcribeServer struct {
	*httptest.Server
	mu     sync.Mutex
	forms  []formCapture
	status int
	reply  string
}

func newTranscribeServer(t *testing.T, status int, reply string) *transcribeServer {
	t.Helper()

	ts := &transcribeServer{status: status, reply: reply}
	ts.Server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if err := r.ParseMultipartForm(1 << 20); err != nil {
			t.Errorf("разбор multipart: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}

		capture := formCapture{
			Model:          r.FormValue("model"),
			Language:       r.FormValue("language"),
			ResponseFormat: r.FormValue("response_format"),
			Temperature:    r.FormValue("temperature"),
		}

		file, header, err := r.FormFile("file")
		if err == nil {
			defer func() { _ = file.Close() }()
			capture.FileName = header.Filename
			capture.ContentType = header.Header.Get("Content-Type")
			data, _ := io.ReadAll(file)
			capture.Content = string(data)
		}

		ts.mu.Lock()
		ts.forms = append(ts.forms, capture)
		ts.mu.Unlock()

		if ts.status != http.StatusOK {
			w.WriteHeader(ts.status)
			_, _ = io.WriteString(w, "ошибка распознавания")
			return
		}

		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, ts.reply)
	}))
	t.Cleanup(ts.Close)

	return ts
}

func (ts *transcribeServer) last() formCapture {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return ts.forms[len(ts.forms)-1]
}

func (ts *transcribeServer) count() int {
	ts.mu.Lock()
	defer ts.mu.Unlock()
	return len(ts.forms)
}

// writeAudio создаёт временный файл с заданным расширением.
func writeAudio(t *testing.T, name, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("подготовка файла: %v", err)
	}
	return path
}

func newTestWhisper(url string) *Whisper {
	return NewWhisper(WhisperConfig{
		BaseURL:  url,
		Model:    "Systran/faster-whisper-large-v3",
		Language: "ru",
		Timeout:  2 * time.Second,
	})
}

func TestWhisperTranscribe(t *testing.T) {
	server := newTranscribeServer(t, http.StatusOK, `{"text":"  привет  ","language":"ru"}`)
	path := writeAudio(t, "meeting.ogg", "аудиоданные")

	result, err := newTestWhisper(server.URL).Transcribe(context.Background(), Request{
		Path:     path,
		FileName: "разговор.ogg",
	})
	if err != nil {
		t.Fatalf("Transcribe() вернул ошибку: %v", err)
	}

	if result.Text != "привет" {
		t.Errorf("Text = %q", result.Text)
	}
	if result.Language != "ru" {
		t.Errorf("Language = %q", result.Language)
	}
	if result.Provider != "whisper/Systran/faster-whisper-large-v3" {
		t.Errorf("Provider = %q", result.Provider)
	}

	form := server.last()
	if form.Model != "Systran/faster-whisper-large-v3" {
		t.Errorf("model = %q", form.Model)
	}
	if form.Language != "ru" {
		t.Errorf("language = %q", form.Language)
	}
	if form.ResponseFormat != "verbose_json" {
		t.Errorf("response_format = %q", form.ResponseFormat)
	}
	if form.Temperature != "0" {
		t.Errorf("temperature = %q", form.Temperature)
	}
	if form.FileName != "разговор.ogg" {
		t.Errorf("filename = %q", form.FileName)
	}
	if form.ContentType != "audio/ogg" {
		t.Errorf("content-type файла = %q", form.ContentType)
	}
	if form.Content != "аудиоданные" {
		t.Errorf("содержимое файла = %q", form.Content)
	}
}

func TestWhisperLanguageFallback(t *testing.T) {
	server := newTranscribeServer(t, http.StatusOK, `{"text":"текст"}`)
	path := writeAudio(t, "meeting.mp3", "звук")

	result, err := newTestWhisper(server.URL).Transcribe(context.Background(), Request{Path: path})
	if err != nil {
		t.Fatalf("Transcribe() вернул ошибку: %v", err)
	}

	if result.Language != "ru" {
		t.Errorf("Language = %q, ожидался ru из конфигурации", result.Language)
	}
	if form := server.last(); form.Language != "ru" {
		t.Errorf("language в форме = %q", form.Language)
	}
	if form := server.last(); form.FileName != "meeting.mp3" {
		t.Errorf("filename = %q", form.FileName)
	}
	if form := server.last(); form.ContentType != "audio/mpeg" {
		t.Errorf("content-type = %q", form.ContentType)
	}
}

func TestWhisperMissingFileMakesNoRequest(t *testing.T) {
	server := newTranscribeServer(t, http.StatusOK, `{"text":"не должно вызываться"}`)

	_, err := newTestWhisper(server.URL).Transcribe(context.Background(), Request{
		Path: filepath.Join(t.TempDir(), "нет-такого.ogg"),
	})
	if !errors.Is(err, client.ErrInvalidRequest) {
		t.Fatalf("ожидалась ErrInvalidRequest, получено: %v", err)
	}
	if server.count() != 0 {
		t.Errorf("запросов = %d, ожидалось 0", server.count())
	}
}

func TestWhisperEmptyTextIsRejected(t *testing.T) {
	server := newTranscribeServer(t, http.StatusOK, `{"text":"   "}`)
	path := writeAudio(t, "meeting.ogg", "звук")

	_, err := newTestWhisper(server.URL).Transcribe(context.Background(), Request{Path: path})
	if !errors.Is(err, client.ErrRejected) {
		t.Fatalf("ожидалась ErrRejected, получено: %v", err)
	}
}

func TestWhisperStatuses(t *testing.T) {
	cases := []struct {
		status int
		want   error
	}{
		{http.StatusBadRequest, client.ErrRejected},
		{http.StatusNotFound, client.ErrRejected},
		{http.StatusInternalServerError, client.ErrUnavailable},
		{http.StatusServiceUnavailable, client.ErrUnavailable},
	}

	for _, tc := range cases {
		t.Run(http.StatusText(tc.status), func(t *testing.T) {
			server := newTranscribeServer(t, tc.status, "")
			path := writeAudio(t, "meeting.ogg", "звук")

			_, err := newTestWhisper(server.URL).Transcribe(context.Background(), Request{Path: path})
			if !errors.Is(err, tc.want) {
				t.Fatalf("ожидалась %v, получено: %v", tc.want, err)
			}
		})
	}
}

func TestWhisperTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
	}))
	t.Cleanup(server.Close)

	path := writeAudio(t, "meeting.ogg", "звук")
	clientUnderTest := NewWhisper(WhisperConfig{
		BaseURL:  server.URL,
		Model:    "Systran/faster-whisper-large-v3",
		Language: "ru",
		Timeout:  20 * time.Millisecond,
	})

	_, err := clientUnderTest.Transcribe(context.Background(), Request{Path: path})
	if !errors.Is(err, client.ErrTimeout) {
		t.Fatalf("ожидалась ErrTimeout, получено: %v", err)
	}
}

func TestMimeForName(t *testing.T) {
	cases := map[string]string{
		"meeting.ogg":  "audio/ogg",
		"meeting.opus": "audio/ogg",
		"meeting.mp3":  "audio/mpeg",
		"meeting.wav":  "audio/wav",
		"meeting.m4a":  "audio/mp4",
		"meeting.flac": "audio/flac",
		"meeting.bin":  "application/octet-stream",
	}

	for name, want := range cases {
		if got := mimeForName(name); got != want {
			t.Errorf("mimeForName(%q) = %q, ожидалось %q", name, got, want)
		}
	}
}

func TestWhisperProviderWithoutModel(t *testing.T) {
	if got := NewWhisper(WhisperConfig{BaseURL: "http://localhost"}).Provider(); got != ProviderWhisper {
		t.Errorf("Provider() = %q", got)
	}
}

// Имя файла из мессенджера может содержать кавычки: форма должна остаться целой.
func TestWhisperEscapesFileName(t *testing.T) {
	server := newTranscribeServer(t, http.StatusOK, `{"text":"текст"}`)
	path := writeAudio(t, "meeting.ogg", "звук")

	if _, err := newTestWhisper(server.URL).Transcribe(context.Background(), Request{
		Path:     path,
		FileName: `плохое "имя".ogg`,
	}); err != nil {
		t.Fatalf("Transcribe() вернул ошибку: %v", err)
	}

	if form := server.last(); form.FileName != `плохое "имя".ogg` {
		t.Errorf("filename = %q", form.FileName)
	}
}
