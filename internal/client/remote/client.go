// Package remote — gRPC-клиент, реализующий интерфейс cli.Service.
//
// Пакет выделен для отдельного клиентского бинаря: он не знает ни про
// PostgreSQL, ни про пул воркеров, ни про speech/LLM. Всё, что ему нужно, —
// адрес сервера и контракт из api/proto.
package remote

import (
	"context"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"

	"github.com/google/uuid"

	transport "github.com/subtotalstew/meeting-assistant/internal/api/grpc"
	"github.com/subtotalstew/meeting-assistant/internal/api/proto/meetingv1"
	"github.com/subtotalstew/meeting-assistant/internal/domain"
)

// defaultTimeout — предел на один RPC. Ожидание обработки идёт опросом
// статуса, поэтому отдельный вызов короткий.
const defaultTimeout = 30 * time.Second

// Client — реализация cli.Service поверх gRPC.
type Client struct {
	conn *grpc.ClientConn
	api  meetingv1.MeetingServiceClient
}

// New создаёт клиент.
//
// target — адрес сервера в форме gRPC (host:port). Соединение ленивое:
// первый запрос установит его, а недоступность сервера проявится понятной
// ошибкой в конкретной команде, а не при старте клиента.
func New(target string, options ...grpc.DialOption) (*Client, error) {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil, fmt.Errorf("не указан адрес сервера: задайте MEETING_SERVER_ADDR")
	}

	if _, _, err := net.SplitHostPort(target); err != nil {
		return nil, fmt.Errorf("некорректный адрес сервера %q: ожидается host:port", target)
	}

	if len(options) == 0 {
		// Демо и локальная сеть: TLS не настроен, это зафиксировано в README.
		options = []grpc.DialOption{grpc.WithTransportCredentials(insecure.NewCredentials())}
	}

	conn, err := grpc.NewClient(target, options...)
	if err != nil {
		return nil, fmt.Errorf("подключение к серверу %s: %w", target, err)
	}

	return &Client{conn: conn, api: meetingv1.NewMeetingServiceClient(conn)}, nil
}

// Close закрывает соединение.
func (c *Client) Close() error {
	return c.conn.Close()
}

// EnsureUser регистрирует пользователя по внешнему идентификатору.
func (c *Client) EnsureUser(ctx context.Context, externalID string) (domain.User, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.EnsureUser(ctx, &meetingv1.EnsureUserRequest{ExternalId: externalID})
	if err != nil {
		return domain.User{}, toError(err)
	}

	user := response.GetUser()
	id, err := uuid.Parse(user.GetId())
	if err != nil {
		return domain.User{}, fmt.Errorf("некорректный ответ сервера: id пользователя %q", user.GetId())
	}

	return domain.User{
		ID:         id,
		ExternalID: user.GetExternalId(),
		CreatedAt:  parseTime(user.GetCreatedAt()),
	}, nil
}

// LoadMeeting отправляет файл встречи на сервер потоком.
//
// Файл читается кусками и уходит по сети без загрузки в память: длинные
// записи могут занимать сотни мегабайт.
func (c *Client) LoadMeeting(ctx context.Context, userID uuid.UUID, path string) (domain.Meeting, error) {
	file, err := os.Open(path)
	if err != nil {
		return domain.Meeting{}, fmt.Errorf("%w: файл не найден: %s", domain.ErrValidation, path)
	}
	defer func() { _ = file.Close() }()

	stream, err := c.api.CreateMeeting(ctx)
	if err != nil {
		return domain.Meeting{}, toError(err)
	}

	metadata := &meetingv1.CreateMeetingMetadata{
		UserId:   userID.String(),
		FileName: fileName(path),
	}
	if err := stream.Send(&meetingv1.CreateMeetingRequest{
		Payload: &meetingv1.CreateMeetingRequest_Metadata{Metadata: metadata},
	}); err != nil {
		return domain.Meeting{}, toError(err)
	}

	buffer := make([]byte, 64<<10)
	for {
		read, readErr := file.Read(buffer)
		if read > 0 {
			chunk := &meetingv1.CreateMeetingRequest{
				Payload: &meetingv1.CreateMeetingRequest_Chunk{Chunk: buffer[:read]},
			}
			if err := stream.Send(chunk); err != nil {
				return domain.Meeting{}, toError(err)
			}
		}
		if readErr != nil {
			if readErr == io.EOF {
				break
			}
			return domain.Meeting{}, fmt.Errorf("чтение файла %s: %w", path, readErr)
		}
	}

	meeting, err := stream.CloseAndRecv()
	if err != nil {
		return domain.Meeting{}, toError(err)
	}

	return fromMeeting(meeting), nil
}

// ListMeetings возвращает встречи пользователя. limit — предел из настроек клиента.
func (c *Client) ListMeetings(ctx context.Context, userID uuid.UUID, limit int) ([]domain.MeetingItem, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.ListMeetings(ctx, &meetingv1.ListMeetingsRequest{
		UserId: userID.String(),
		Limit:  int32(limit),
	})
	if err != nil {
		return nil, toError(err)
	}

	items := make([]domain.MeetingItem, 0, len(response.GetMeetings()))
	for _, item := range response.GetMeetings() {
		items = append(items, domain.MeetingItem{
			Meeting:        fromMeeting(item.GetMeeting()),
			SummaryPreview: item.GetSummaryPreview(),
		})
	}

	return items, nil
}

// Status возвращает состояние обработки встречи.
func (c *Client) Status(ctx context.Context, userID, meetingID uuid.UUID) (MeetingStatus, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.GetStatus(ctx, &meetingv1.GetStatusRequest{
		UserId:    userID.String(),
		MeetingId: meetingID.String(),
	})
	if err != nil {
		return MeetingStatus{}, toError(err)
	}

	return MeetingStatus{
		Meeting: fromMeeting(response.GetMeeting()),
		Task:    fromTask(response.GetTask()),
	}, nil
}

// Transcription возвращает транскрипцию встречи.
func (c *Client) Transcription(ctx context.Context, userID, meetingID uuid.UUID) (domain.Transcription, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.GetTranscription(ctx, &meetingv1.GetTranscriptionRequest{
		UserId:    userID.String(),
		MeetingId: meetingID.String(),
	})
	if err != nil {
		return domain.Transcription{}, toError(err)
	}

	return domain.Transcription{
		MeetingID: meetingID,
		Text:      response.GetText(),
		Language:  response.GetLanguage(),
		Provider:  response.GetProvider(),
		CreatedAt: parseTime(response.GetCreatedAt()),
	}, nil
}

// Summary возвращает краткую выжимку встречи.
func (c *Client) Summary(ctx context.Context, userID, meetingID uuid.UUID) (domain.Summary, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.GetSummary(ctx, &meetingv1.GetSummaryRequest{
		UserId:    userID.String(),
		MeetingId: meetingID.String(),
	})
	if err != nil {
		return domain.Summary{}, toError(err)
	}

	return domain.Summary{
		MeetingID: meetingID,
		Text:      response.GetText(),
		Provider:  response.GetProvider(),
		CreatedAt: parseTime(response.GetCreatedAt()),
	}, nil
}

// Search ищет встречи пользователя по тексту.
func (c *Client) Search(ctx context.Context, userID uuid.UUID, query string) ([]domain.SearchHit, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.Search(ctx, &meetingv1.SearchRequest{
		UserId: userID.String(),
		Query:  query,
	})
	if err != nil {
		return nil, toError(err)
	}

	hits := make([]domain.SearchHit, 0, len(response.GetHits()))
	for _, hit := range response.GetHits() {
		meetingID, _ := uuid.Parse(hit.GetMeetingId())
		hits = append(hits, domain.SearchHit{
			MeetingID: meetingID,
			Title:     hit.GetTitle(),
			Status:    transport.FromProtoStatus(hit.GetStatus()),
			CreatedAt: parseTime(hit.GetCreatedAt()),
			Snippet:   hit.GetSnippet(),
		})
	}

	return hits, nil
}

// Ask задаёт вопрос по материалам встречи.
func (c *Client) Ask(ctx context.Context, userID, meetingID uuid.UUID, question string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.Ask(ctx, &meetingv1.AskRequest{
		UserId:    userID.String(),
		MeetingId: meetingID.String(),
		Question:  question,
	})
	if err != nil {
		return "", toError(err)
	}

	return response.GetAnswer(), nil
}

// Retry возвращает встречу в очередь обработки.
func (c *Client) Retry(ctx context.Context, userID, meetingID uuid.UUID) (RetryResult, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.Retry(ctx, &meetingv1.RetryRequest{
		UserId:    userID.String(),
		MeetingId: meetingID.String(),
	})
	if err != nil {
		return RetryResult{}, toError(err)
	}

	return RetryResult{
		Meeting:        fromMeeting(response.GetMeeting()),
		AlreadyPending: response.GetAlreadyPending(),
	}, nil
}

// DeleteMeeting удаляет встречу пользователя.
func (c *Client) DeleteMeeting(ctx context.Context, userID, meetingID uuid.UUID) error {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	_, err := c.api.DeleteMeeting(ctx, &meetingv1.DeleteMeetingRequest{
		UserId:    userID.String(),
		MeetingId: meetingID.String(),
	})
	return toError(err)
}

// Stats возвращает агрегаты по встречам пользователя.
func (c *Client) Stats(ctx context.Context, userID uuid.UUID) (domain.Stats, error) {
	ctx, cancel := context.WithTimeout(ctx, defaultTimeout)
	defer cancel()

	response, err := c.api.Stats(ctx, &meetingv1.StatsRequest{UserId: userID.String()})
	if err != nil {
		return domain.Stats{}, toError(err)
	}

	byStatus := make(map[domain.Status]int, len(response.GetByStatus()))
	for _, item := range response.GetByStatus() {
		byStatus[transport.FromProtoStatus(item.GetStatus())] = int(item.GetCount())
	}

	return domain.Stats{
		Total:         int(response.GetTotal()),
		ByStatus:      byStatus,
		Questions:     int(response.GetQuestions()),
		AvgProcessing: time.Duration(response.GetAvgProcessingMs()) * time.Millisecond,
	}, nil
}

// MeetingStatus — состояние обработки встречи для cli.Service.
type MeetingStatus struct {
	Meeting domain.Meeting
	Task    domain.Task
}

// RetryResult — итог повторной постановки в очередь для cli.Service.
type RetryResult struct {
	Meeting        domain.Meeting
	AlreadyPending bool
}
