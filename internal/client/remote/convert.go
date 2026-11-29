package remote

import (
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/google/uuid"

	"github.com/subtotalstew/meeting-assistant/internal/api/grpc"
	"github.com/subtotalstew/meeting-assistant/internal/api/proto/meetingv1"
	"github.com/subtotalstew/meeting-assistant/internal/domain"
)

// ErrNotReady — материалы встречи ещё не готовы.
//
// Локальное объявление нужно, чтобы пакет cli не тянул в клиентский бинарь
// весь пакет service. Текст совпадает с service.ErrNotReady, а сервер
// помечает этот случай префиксом в сообщении и кодом FailedPrecondition.
var ErrNotReady = errors.New("материалы встречи ещё не готовы")

// notReadyPrefix — начало сообщения сервера для ErrNotReady.
const notReadyPrefix = "материалы встречи ещё не готовы"

// toError переводит gRPC-статус в доменную ошибку.
//
// CLI проверяет ошибки через errors.Is, поэтому клиент обязан вернуть те же
// доменные значения, что и in-process режим. Код сообщает класс ошибки,
// а текст сервера — детали, которые пользователь и так видел в CLI.
func toError(err error) error {
	if err == nil {
		return nil
	}

	grpcStatus, ok := status.FromError(err)
	if !ok {
		return err
	}

	message := grpcStatus.Message()

	switch grpcStatus.Code() {
	case codes.NotFound:
		return fmt.Errorf("%w: %s", domain.ErrNotFound, message)
	case codes.InvalidArgument:
		return fmt.Errorf("%w: %s", domain.ErrValidation, message)
	case codes.FailedPrecondition:
		if strings.HasPrefix(message, notReadyPrefix) {
			return fmt.Errorf("%w: %s", ErrNotReady, message)
		}
		return fmt.Errorf("%w: %s", domain.ErrInvalidTransition, message)
	case codes.Aborted, codes.AlreadyExists:
		return fmt.Errorf("%w: %s", domain.ErrConflict, message)
	case codes.Canceled:
		return fmt.Errorf("запрос отменён: %s", message)
	case codes.DeadlineExceeded:
		return fmt.Errorf("сервер не ответил вовремя: %s", message)
	case codes.Unavailable:
		return fmt.Errorf("сервер недоступен: %s", message)
	default:
		if grpcStatus.Code() == codes.Internal || grpcStatus.Code() == codes.Unknown {
			return errors.New(message)
		}
		return err
	}
}

// fromMeeting переводит встречу из protobuf.
func fromMeeting(message *meetingv1.Meeting) domain.Meeting {
	if message == nil {
		return domain.Meeting{}
	}

	meetingID, _ := uuid.Parse(message.GetId())
	userID, _ := uuid.Parse(message.GetUserId())

	return domain.Meeting{
		ID:        meetingID,
		UserID:    userID,
		Title:     message.GetTitle(),
		FileName:  message.GetFileName(),
		Status:    grpc.FromProtoStatus(message.GetStatus()),
		Error:     message.GetError(),
		CreatedAt: parseTime(message.GetCreatedAt()),
		UpdatedAt: parseTime(message.GetUpdatedAt()),
	}
}

// fromTask переводит задачу из protobuf.
func fromTask(message *meetingv1.Task) domain.Task {
	if message == nil {
		return domain.Task{}
	}

	taskID, _ := uuid.Parse(message.GetId())
	meetingID, _ := uuid.Parse(message.GetMeetingId())

	return domain.Task{
		ID:         taskID,
		MeetingID:  meetingID,
		Status:     grpc.FromProtoStatus(message.GetStatus()),
		Attempts:   int(message.GetAttempts()),
		Error:      message.GetError(),
		StartedAt:  parseOptionalTime(message.GetStartedAt()),
		FinishedAt: parseOptionalTime(message.GetFinishedAt()),
		CreatedAt:  parseTime(message.GetCreatedAt()),
		UpdatedAt:  parseTime(message.GetUpdatedAt()),
	}
}

// parseTime разбирает время сервера из RFC3339.
func parseTime(raw string) time.Time {
	if raw == "" {
		return time.Time{}
	}

	parsed, err := time.Parse(time.RFC3339Nano, raw)
	if err != nil {
		return time.Time{}
	}

	return parsed
}

// parseOptionalTime возвращает указатель на разобранное время или nil.
func parseOptionalTime(raw string) *time.Time {
	if raw == "" {
		return nil
	}

	parsed := parseTime(raw)
	if parsed.IsZero() {
		return nil
	}

	return &parsed
}

// fileName вырезает имя файла из пути: сервер не должен видеть пути клиента.
func fileName(path string) string {
	return filepath.Base(path)
}
