// Package grpc — gRPC-транспорт между отдельным клиентским бинарём и сервером.
//
// Пакет не содержит бизнес-логики: каждый метод сервера переводит сообщение
// protobuf в вызов Service, а результат — обратно в protobuf. Поэтому
// сервер и клиент (пакет client/remote) разделяют только контракт в
// api/proto, а не код.
package grpc

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/google/uuid"

	"github.com/subtotalstew/meeting-assistant/internal/api/proto/meetingv1"
	"github.com/subtotalstew/meeting-assistant/internal/domain"
	"github.com/subtotalstew/meeting-assistant/internal/service"
)

// MeetingStatus — состояние обработки встречи.
//
// Повторяет поля domain-сущностей, но не ссылается на service.MeetingStatus
// напрямую: транспорт описывает то, что умеет, сам.
type MeetingStatus struct {
	Meeting domain.Meeting
	Task    domain.Task
}

// RetryResult — итог повторной постановки в очередь.
type RetryResult struct {
	Meeting        domain.Meeting
	AlreadyPending bool
}

// Service — то, что gRPC-слою нужно от сценариев.
//
// Интерфейс объявлен на стороне транспорта: сервер принимает настоящий
// service.Service, а тесты — фейк.
type Service interface {
	EnsureUser(ctx context.Context, externalID string) (domain.User, error)
	LoadMeeting(ctx context.Context, userID uuid.UUID, path string) (domain.Meeting, error)
	ListMeetings(ctx context.Context, userID uuid.UUID, limit int) ([]domain.MeetingItem, error)
	Status(ctx context.Context, userID, meetingID uuid.UUID) (MeetingStatus, error)
	Transcription(ctx context.Context, userID, meetingID uuid.UUID) (domain.Transcription, error)
	Summary(ctx context.Context, userID, meetingID uuid.UUID) (domain.Summary, error)
	Search(ctx context.Context, userID uuid.UUID, query string) ([]domain.SearchHit, error)
	Ask(ctx context.Context, userID, meetingID uuid.UUID, question string) (string, error)
	Retry(ctx context.Context, userID, meetingID uuid.UUID) (RetryResult, error)
	DeleteMeeting(ctx context.Context, userID, meetingID uuid.UUID) error
	Stats(ctx context.Context, userID uuid.UUID) (domain.Stats, error)
}

// Uploader сохраняет присланный файл и возвращает путь к нему на сервере.
type Uploader interface {
	Save(ctx context.Context, fileName string, content io.Reader) (path string, err error)
}

// Server реализует MeetingServiceServer.
type Server struct {
	meetingv1.UnimplementedMeetingServiceServer

	svc      Service
	uploads  Uploader
	log      *slog.Logger
	notReady func(error) bool
}

// Config — настройки gRPC-сервера.
type Config struct {
	Logger *slog.Logger
	// Uploader хранит присланные файлы до обработки.
	Uploader Uploader
	// NotReady проверяет ошибку «материалы ещё не готовы».
	// По умолчанию — сопоставление с service.ErrNotReady.
	NotReady func(error) bool
}

// NewServer создаёт gRPC-сервер над сценариями.
func NewServer(svc Service, cfg Config) *Server {
	log := cfg.Logger
	if log == nil {
		log = slog.Default()
	}

	notReady := cfg.NotReady
	if notReady == nil {
		notReady = func(err error) bool {
			return errors.Is(err, service.ErrNotReady)
		}
	}

	return &Server{svc: svc, uploads: cfg.Uploader, log: log, notReady: notReady}
}

// EnsureUser регистрирует пользователя по внешнему идентификатору.
func (s *Server) EnsureUser(ctx context.Context, req *meetingv1.EnsureUserRequest) (*meetingv1.EnsureUserResponse, error) {
	user, err := s.svc.EnsureUser(ctx, req.GetExternalId())
	if err != nil {
		return nil, s.toStatus(ctx, "EnsureUser", err)
	}

	return &meetingv1.EnsureUserResponse{User: newUser(user)}, nil
}

// CreateMeeting принимает файл потоком и ставит встречу в очередь.
//
// Первым сообщением обязан прийти metadata с user_id и именем файла; дальше
// идут куски файла. Путь для service.LoadMeeting сервер получает от Uploader:
// клиент не может передать путь к своей файловой системе.
func (s *Server) CreateMeeting(stream meetingv1.MeetingService_CreateMeetingServer) error {
	ctx := stream.Context()

	if s.uploads == nil {
		return status.Error(codes.FailedPrecondition, "приём файлов не настроен")
	}

	first, err := stream.Recv()
	if err != nil {
		if errors.Is(err, io.EOF) {
			return status.Error(codes.InvalidArgument, "не получены метаданные загрузки")
		}
		return s.toStatus(ctx, "CreateMeeting", err)
	}

	metadata := first.GetMetadata()
	if metadata == nil {
		return status.Error(codes.InvalidArgument, "первым сообщением должны быть метаданные загрузки")
	}

	userID, err := uuid.Parse(metadata.GetUserId())
	if err != nil {
		return status.Error(codes.InvalidArgument, "некорректный user_id: ожидается UUID")
	}

	reader, writer := io.Pipe()

	// Получение потока в отдельной горутине: Uploader читает из io.Reader
	// и пишет на диск параллельно, без буферизации всего файла в памяти.
	//
	// Канал закрывается по завершении горутины: закрытие канала и есть
	// сигнал «поток закончился успешно», а ошибка приходит значением.
	recvErr := make(chan error, 1)
	go func() {
		defer close(recvErr)
		defer func() { _ = writer.Close() }()

		for {
			message, recvErrInner := stream.Recv()
			if recvErrInner != nil {
				if errors.Is(recvErrInner, io.EOF) {
					return
				}
				recvErr <- recvErrInner
				writer.CloseWithError(recvErrInner)
				return
			}

			if _, err := writer.Write(message.GetChunk()); err != nil {
				return
			}
		}
	}()

	path, saveErr := s.uploads.Save(ctx, metadata.GetFileName(), reader)
	if saveErr != nil {
		// Закрываем приём: иначе горутина получения останется висеть.
		_ = reader.CloseWithError(saveErr)
		return s.toStatus(ctx, "CreateMeeting", saveErr)
	}

	// Дождаться конца потока: без этого ошибка клиента посередине файла
	// осталась бы незамеченной. Канал закрывается без значения при успехе.
	select {
	case err, ok := <-recvErr:
		if ok {
			return s.toStatus(ctx, "CreateMeeting", err)
		}
	case <-ctx.Done():
		return s.toStatus(ctx, "CreateMeeting", ctx.Err())
	}

	meeting, err := s.svc.LoadMeeting(ctx, userID, path)
	if err != nil {
		return s.toStatus(ctx, "CreateMeeting", err)
	}

	return stream.SendAndClose(newMeeting(meeting))
}

// ListMeetings отдаёт встречи пользователя.
func (s *Server) ListMeetings(ctx context.Context, req *meetingv1.ListMeetingsRequest) (*meetingv1.ListMeetingsResponse, error) {
	userID, err := parseUserID(req.GetUserId())
	if err != nil {
		return nil, err
	}

	meetings, err := s.svc.ListMeetings(ctx, userID, int(req.GetLimit()))
	if err != nil {
		return nil, s.toStatus(ctx, "ListMeetings", err)
	}

	items := make([]*meetingv1.MeetingItem, 0, len(meetings))
	for _, meeting := range meetings {
		items = append(items, &meetingv1.MeetingItem{
			Meeting:        newMeeting(meeting.Meeting),
			SummaryPreview: meeting.SummaryPreview,
		})
	}

	return &meetingv1.ListMeetingsResponse{Meetings: items}, nil
}

// GetStatus отдаёт состояние обработки встречи.
func (s *Server) GetStatus(ctx context.Context, req *meetingv1.GetStatusRequest) (*meetingv1.MeetingStatus, error) {
	userID, meetingID, err := parseIDs(req.GetUserId(), req.GetMeetingId())
	if err != nil {
		return nil, err
	}

	result, err := s.svc.Status(ctx, userID, meetingID)
	if err != nil {
		return nil, s.toStatus(ctx, "GetStatus", err)
	}

	return &meetingv1.MeetingStatus{
		Meeting: newMeeting(result.Meeting),
		Task:    newTask(result.Task),
	}, nil
}

// GetTranscription отдаёт транскрипцию встречи.
func (s *Server) GetTranscription(ctx context.Context, req *meetingv1.GetTranscriptionRequest) (*meetingv1.Transcription, error) {
	userID, meetingID, err := parseIDs(req.GetUserId(), req.GetMeetingId())
	if err != nil {
		return nil, err
	}

	transcription, err := s.svc.Transcription(ctx, userID, meetingID)
	if err != nil {
		if s.notReady(err) {
			return nil, status.Error(codes.FailedPrecondition, codesNotReadyMessage)
		}
		return nil, s.toStatus(ctx, "GetTranscription", err)
	}

	return &meetingv1.Transcription{
		MeetingId: transcription.MeetingID.String(),
		Text:      transcription.Text,
		Language:  transcription.Language,
		Provider:  transcription.Provider,
		CreatedAt: formatTime(transcription.CreatedAt),
	}, nil
}

// GetSummary отдаёт краткую выжимку встречи.
func (s *Server) GetSummary(ctx context.Context, req *meetingv1.GetSummaryRequest) (*meetingv1.Summary, error) {
	userID, meetingID, err := parseIDs(req.GetUserId(), req.GetMeetingId())
	if err != nil {
		return nil, err
	}

	summary, err := s.svc.Summary(ctx, userID, meetingID)
	if err != nil {
		if s.notReady(err) {
			return nil, status.Error(codes.FailedPrecondition, codesNotReadyMessage)
		}
		return nil, s.toStatus(ctx, "GetSummary", err)
	}

	return &meetingv1.Summary{
		MeetingId: summary.MeetingID.String(),
		Text:      summary.Text,
		Provider:  summary.Provider,
		CreatedAt: formatTime(summary.CreatedAt),
	}, nil
}

// Search ищет встречи пользователя по тексту.
func (s *Server) Search(ctx context.Context, req *meetingv1.SearchRequest) (*meetingv1.SearchResponse, error) {
	userID, err := parseUserID(req.GetUserId())
	if err != nil {
		return nil, err
	}

	hits, err := s.svc.Search(ctx, userID, req.GetQuery())
	if err != nil {
		return nil, s.toStatus(ctx, "Search", err)
	}

	items := make([]*meetingv1.SearchHit, 0, len(hits))
	for _, hit := range hits {
		items = append(items, &meetingv1.SearchHit{
			MeetingId: hit.MeetingID.String(),
			Title:     hit.Title,
			Status:    toProtoStatus(hit.Status),
			CreatedAt: formatTime(hit.CreatedAt),
			Snippet:   hit.Snippet,
		})
	}

	return &meetingv1.SearchResponse{Hits: items}, nil
}

// Ask отвечает на вопрос по материалам встречи.
func (s *Server) Ask(ctx context.Context, req *meetingv1.AskRequest) (*meetingv1.AskResponse, error) {
	userID, meetingID, err := parseIDs(req.GetUserId(), req.GetMeetingId())
	if err != nil {
		return nil, err
	}

	answer, err := s.svc.Ask(ctx, userID, meetingID, req.GetQuestion())
	if err != nil {
		if s.notReady(err) {
			return nil, status.Error(codes.FailedPrecondition, codesNotReadyMessage)
		}
		return nil, s.toStatus(ctx, "Ask", err)
	}

	return &meetingv1.AskResponse{Answer: answer}, nil
}

// Retry возвращает встречу в очередь обработки.
func (s *Server) Retry(ctx context.Context, req *meetingv1.RetryRequest) (*meetingv1.RetryResponse, error) {
	userID, meetingID, err := parseIDs(req.GetUserId(), req.GetMeetingId())
	if err != nil {
		return nil, err
	}

	result, err := s.svc.Retry(ctx, userID, meetingID)
	if err != nil {
		return nil, s.toStatus(ctx, "Retry", err)
	}

	return &meetingv1.RetryResponse{
		Meeting:        newMeeting(result.Meeting),
		AlreadyPending: result.AlreadyPending,
	}, nil
}

// DeleteMeeting удаляет встречу со связанными данными.
func (s *Server) DeleteMeeting(ctx context.Context, req *meetingv1.DeleteMeetingRequest) (*meetingv1.DeleteMeetingResponse, error) {
	userID, meetingID, err := parseIDs(req.GetUserId(), req.GetMeetingId())
	if err != nil {
		return nil, err
	}

	if err := s.svc.DeleteMeeting(ctx, userID, meetingID); err != nil {
		return nil, s.toStatus(ctx, "DeleteMeeting", err)
	}

	return &meetingv1.DeleteMeetingResponse{}, nil
}

// Stats отдаёт агрегаты по встречам пользователя.
func (s *Server) Stats(ctx context.Context, req *meetingv1.StatsRequest) (*meetingv1.StatsResponse, error) {
	userID, err := parseUserID(req.GetUserId())
	if err != nil {
		return nil, err
	}

	stats, err := s.svc.Stats(ctx, userID)
	if err != nil {
		return nil, s.toStatus(ctx, "Stats", err)
	}

	// Статусы идут в порядке жизненного цикла: порядок map в ответе
	// не определён, а таблица в CLI должна быть устойчивой.
	byStatus := make([]*meetingv1.StatusCount, 0, len(stats.ByStatus))
	for _, statusValue := range domain.AllStatuses() {
		if count, ok := stats.ByStatus[statusValue]; ok {
			byStatus = append(byStatus, &meetingv1.StatusCount{
				Status: toProtoStatus(statusValue),
				Count:  int32(count),
			})
		}
	}

	return &meetingv1.StatsResponse{
		Total:           int32(stats.Total),
		ByStatus:        byStatus,
		Questions:       int32(stats.Questions),
		AvgProcessingMs: stats.AvgProcessing.Milliseconds(),
	}, nil
}

// toStatus переводит доменную ошибку в gRPC-статус.
//
// Клиент восстанавливает доменную ошибку по коду и сообщению, поэтому
// текст оставляем человекочитаемым, а служебные детали пишем в лог.
func (s *Server) toStatus(ctx context.Context, method string, err error) error {
	switch {
	case errors.Is(err, domain.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.Is(err, domain.ErrValidation):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, domain.ErrInvalidTransition), errors.Is(err, domain.ErrConflict):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, err.Error())
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, err.Error())
	default:
		s.log.Error("ошибка обработки запроса", "method", method, "error", err.Error())
		return status.Error(codes.Internal, "внутренняя ошибка сервера")
	}
}

// parseUserID разбирает user_id из запроса.
func parseUserID(raw string) (uuid.UUID, error) {
	userID, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "некорректный user_id: ожидается UUID")
	}
	return userID, nil
}

// parseIDs разбирает user_id и meeting_id.
func parseIDs(rawUser, rawMeeting string) (uuid.UUID, uuid.UUID, error) {
	userID, err := parseUserID(rawUser)
	if err != nil {
		return uuid.Nil, uuid.Nil, err
	}

	meetingID, err := uuid.Parse(strings.TrimSpace(rawMeeting))
	if err != nil {
		return uuid.Nil, uuid.Nil, status.Error(codes.InvalidArgument, "некорректный meeting_id: ожидается UUID")
	}

	return userID, meetingID, nil
}
