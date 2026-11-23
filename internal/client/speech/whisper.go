package speech

import (
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/textproto"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/subtotalstew/meeting-assistant/internal/client"
	"github.com/subtotalstew/meeting-assistant/internal/client/transport"
)

// ProviderWhisper — имя провайдера в конфигурации.
const ProviderWhisper = "whisper"

// defaultWhisperTimeout — предел одного распознавания, если конфигурация пуста.
const defaultWhisperTimeout = 10 * time.Minute

// WhisperConfig — параметры клиента OpenAI-совместимого ASR.
type WhisperConfig struct {
	BaseURL  string
	Model    string
	Language string
	Timeout  time.Duration
}

// Whisper — клиент speaches / faster-whisper.
//
// Использует POST /audio/transcriptions с multipart/form-data. Файл не читается
// в память целиком: он передаётся потоком через io.Pipe, поэтому встреча на
// несколько часов не съедает память процесса.
type Whisper struct {
	baseURL    string
	model      string
	language   string
	timeout    time.Duration
	httpClient *http.Client
}

// NewWhisper создаёт клиент распознавания речи.
func NewWhisper(cfg WhisperConfig) *Whisper {
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = defaultWhisperTimeout
	}

	return &Whisper{
		baseURL:    strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/"),
		model:      strings.TrimSpace(cfg.Model),
		language:   strings.TrimSpace(cfg.Language),
		timeout:    timeout,
		httpClient: &http.Client{},
	}
}

// Provider возвращает имя провайдера вместе с моделью: оно попадает в базу.
func (w *Whisper) Provider() string {
	if w.model == "" {
		return ProviderWhisper
	}
	return ProviderWhisper + "/" + w.model
}

// transcriptionResponse — нужная часть ответа в формате verbose_json.
type transcriptionResponse struct {
	Text     string `json:"text"`
	Language string `json:"language"`
}

// Transcribe отправляет файл на распознавание и возвращает текст.
func (w *Whisper) Transcribe(ctx context.Context, req Request) (Result, error) {
	path := strings.TrimSpace(req.Path)
	if path == "" {
		return Result{}, client.New(w.Provider(), "transcribe", client.ErrInvalidRequest,
			errors.New("не задан путь к файлу"))
	}

	file, err := os.Open(path)
	if err != nil {
		return Result{}, client.New(w.Provider(), "transcribe", client.ErrInvalidRequest,
			fmt.Errorf("открытие файла: %w", err))
	}
	defer func() { _ = file.Close() }()

	if info, statErr := file.Stat(); statErr == nil && info.IsDir() {
		return Result{}, client.New(w.Provider(), "transcribe", client.ErrInvalidRequest,
			errors.New("путь указывает на каталог, а не на файл"))
	}

	name := strings.TrimSpace(req.FileName)
	if name == "" {
		name = filepath.Base(path)
	}

	language := strings.TrimSpace(req.Language)
	if language == "" {
		language = w.language
	}

	ctx, cancel := context.WithTimeout(ctx, w.timeout)
	defer cancel()

	bodyReader, bodyWriter := io.Pipe()
	writer := multipart.NewWriter(bodyWriter)
	writeDone := make(chan error, 1)

	go func() {
		writeErr := w.writeParts(writer, file, name, language)
		if closeErr := writer.Close(); writeErr == nil {
			writeErr = closeErr
		}
		// Закрываем трубу с причиной: читающая сторона (HTTP-транспорт)
		// не должна ждать данных, которых уже не будет.
		_ = bodyWriter.CloseWithError(writeErr)
		writeDone <- writeErr
	}()

	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost,
		w.baseURL+"/audio/transcriptions", bodyReader)
	if err != nil {
		_ = bodyReader.CloseWithError(err)
		// Ждём горутину, иначе она переживёт запрос. Её ошибку здесь не
		// возвращаем: запрос уже отброшен, важнее причина отмены.
		drainWriter(writeDone)
		return Result{}, client.New(w.Provider(), "transcribe", client.ErrInvalidRequest, err)
	}
	httpReq.Header.Set("Content-Type", writer.FormDataContentType())
	httpReq.Header.Set("Accept", "application/json")

	resp, err := transport.Do(ctx, w.httpClient, w.Provider(), "transcribe", httpReq)
	if err != nil {
		// Сервер мог ответить ошибкой, не дочитав тело: освобождаем писателя.
		_ = bodyReader.CloseWithError(err)
		drainWriter(writeDone)
		return Result{}, err
	}

	var out transcriptionResponse
	decodeErr := transport.DecodeJSON(resp, &out)
	writeErr := <-writeDone

	if decodeErr != nil {
		return Result{}, client.New(w.Provider(), "transcribe", client.ErrUnavailable, decodeErr)
	}
	if writeErr != nil {
		return Result{}, client.New(w.Provider(), "transcribe", client.ErrUnavailable,
			fmt.Errorf("отправка файла: %w", writeErr))
	}

	text := strings.TrimSpace(out.Text)
	if text == "" {
		return Result{}, client.New(w.Provider(), "transcribe", client.ErrRejected,
			errors.New("сервис вернул пустую транскрипцию"))
	}

	resultLanguage := strings.TrimSpace(out.Language)
	if resultLanguage == "" {
		resultLanguage = language
	}

	return Result{Text: text, Language: resultLanguage, Provider: w.Provider()}, nil
}

// drainWriter ждёт завершения горутины записи, когда её ошибка уже не нужна:
// главное — не оставить её работать после возврата из Transcribe.
func drainWriter(done <-chan error) {
	if err := <-done; err != nil {
		// Ошибка записи при уже отклонённом запросе не меняет результат.
		_ = err
	}
}

// writeParts заполняет multipart-форму. Файл копируется потоком.
func (w *Whisper) writeParts(writer *multipart.Writer, file *os.File, name, language string) error {
	if w.model != "" {
		if err := writer.WriteField("model", w.model); err != nil {
			return fmt.Errorf("поле model: %w", err)
		}
	}
	if language != "" {
		if err := writer.WriteField("language", language); err != nil {
			return fmt.Errorf("поле language: %w", err)
		}
	}
	if err := writer.WriteField("response_format", "verbose_json"); err != nil {
		return fmt.Errorf("поле response_format: %w", err)
	}
	if err := writer.WriteField("temperature", "0"); err != nil {
		return fmt.Errorf("поле temperature: %w", err)
	}
	// Порог VAD отключаем: без него Whisper теряет паузы и приклеивает
	// предложения друг к другу без точек, и протокол получается хуже.
	if err := writer.WriteField("vad_filter", "false"); err != nil {
		return fmt.Errorf("поле vad_filter: %w", err)
	}

	part, err := writer.CreatePart(multipartHeader(name))
	if err != nil {
		return fmt.Errorf("заголовок файла: %w", err)
	}
	if _, err := io.Copy(part, file); err != nil {
		return fmt.Errorf("чтение файла %s: %w", file.Name(), err)
	}

	return nil
}

// multipartHeader собирает заголовок части с файлом.
//
// mime.FormatMediaType сам экранирует кавычки и нелатинские символы в имени,
// поэтому имя из мессенджера не сломает разбор формы на сервере.
func multipartHeader(name string) textproto.MIMEHeader {
	disposition := mime.FormatMediaType("form-data", map[string]string{
		"name":     "file",
		"filename": name,
	})
	return textproto.MIMEHeader{
		"Content-Disposition": {disposition},
		"Content-Type":        {mimeForName(name)},
	}
}

// mimeForName определяет MIME по расширению.
func mimeForName(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".ogg", ".opus":
		return "audio/ogg"
	case ".mp3":
		return "audio/mpeg"
	case ".wav":
		return "audio/wav"
	case ".m4a":
		return "audio/mp4"
	case ".flac":
		return "audio/flac"
	default:
		return "application/octet-stream"
	}
}
