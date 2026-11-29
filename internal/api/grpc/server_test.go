package grpc

import (
	"context"
	"errors"
	"net"
	"testing"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/grpc/test/bufconn"

	"github.com/google/uuid"

	"github.com/subtotalstew/meeting-assistant/internal/api/proto/meetingv1"
	"github.com/subtotalstew/meeting-assistant/internal/domain"
	"github.com/subtotalstew/meeting-assistant/internal/service"
)

// clientFor поднимает сервер на bufconn — без портов и сети.
func clientFor(t *testing.T, svc Service, uploader Uploader) meetingv1.MeetingServiceClient {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	server := grpc.NewServer()
	meetingv1.RegisterMeetingServiceServer(server, NewServer(svc, Config{Uploader: uploader}))

	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(server.Stop)

	conn, err := grpc.NewClient("passthrough:///bufconn",
		grpc.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpc.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("подключение к тестовому серверу: %v", err)
	}
	t.Cleanup(func() { _ = conn.Close() })

	return meetingv1.NewMeetingServiceClient(conn)
}

func TestEnsureUser(t *testing.T) {
	client := clientFor(t, &fakeService{}, nil)

	response, err := client.EnsureUser(context.Background(), &meetingv1.EnsureUserRequest{ExternalId: "alice"})
	if err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}
	if response.GetUser().GetExternalId() != "alice" {
		t.Errorf("external_id = %q", response.GetUser().GetExternalId())
	}
	if response.GetUser().GetId() == "" {
		t.Error("не вернулся id пользователя")
	}
}

func TestEnsureUserRejectsEmptyIdentifier(t *testing.T) {
	client := clientFor(t, &fakeService{err: errors.New("x")}, nil)

	_, err := client.EnsureUser(context.Background(), &meetingv1.EnsureUserRequest{})
	if status.Code(err) != codes.Internal {
		t.Fatalf("код = %s, ожидался Internal", status.Code(err))
	}
}

func TestCreateMeetingStreamsFile(t *testing.T) {
	userID := uuid.New()
	svc := &fakeService{}
	uploader := &memoryUploader{}
	client := clientFor(t, svc, uploader)

	stream, err := client.CreateMeeting(context.Background())
	if err != nil {
		t.Fatalf("CreateMeeting: %v", err)
	}

	if err := stream.Send(&meetingv1.CreateMeetingRequest{
		Payload: &meetingv1.CreateMeetingRequest_Metadata{
			Metadata: &meetingv1.CreateMeetingMetadata{UserId: userID.String(), FileName: "sprint.ogg"},
		},
	}); err != nil {
		t.Fatalf("отправка метаданных: %v", err)
	}

	for _, chunk := range []string{"первый ", "кусок"} {
		if err := stream.Send(&meetingv1.CreateMeetingRequest{
			Payload: &meetingv1.CreateMeetingRequest_Chunk{Chunk: []byte(chunk)},
		}); err != nil {
			t.Fatalf("отправка куска: %v", err)
		}
	}

	meeting, err := stream.CloseAndRecv()
	if err != nil {
		t.Fatalf("CloseAndRecv: %v", err)
	}

	if uploader.name != "sprint.ogg" || uploader.content != "первый кусок" {
		t.Errorf("загрузчик получил %q: %q", uploader.name, uploader.content)
	}
	if svc.gotPath != "/uploads/sprint.ogg" {
		t.Errorf("в сервис ушёл путь %q", svc.gotPath)
	}
	if svc.gotUserID != userID {
		t.Errorf("в сервис ушёл user_id %s", svc.gotUserID)
	}
	if meeting.GetStatus() != meetingv1.Status_STATUS_CREATED {
		t.Errorf("статус = %s", meeting.GetStatus())
	}
}

func TestCreateMeetingRequiresMetadataFirst(t *testing.T) {
	client := clientFor(t, &fakeService{}, &memoryUploader{})

	stream, err := client.CreateMeeting(context.Background())
	if err != nil {
		t.Fatalf("CreateMeeting: %v", err)
	}

	if err := stream.Send(&meetingv1.CreateMeetingRequest{
		Payload: &meetingv1.CreateMeetingRequest_Chunk{Chunk: []byte("x")},
	}); err != nil {
		t.Fatalf("отправка куска: %v", err)
	}

	_, err = stream.CloseAndRecv()
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("код = %s, ожидался InvalidArgument", status.Code(err))
	}
}

func TestListMeetingsPassesLimit(t *testing.T) {
	meetingID := uuid.New()
	svc := &fakeService{meetings: []domain.MeetingItem{
		{Meeting: domain.Meeting{ID: meetingID, Status: domain.StatusCompleted}, SummaryPreview: "итоги"},
	}}
	client := clientFor(t, svc, nil)

	userID := uuid.New()
	response, err := client.ListMeetings(context.Background(), &meetingv1.ListMeetingsRequest{
		UserId: userID.String(),
		Limit:  7,
	})
	if err != nil {
		t.Fatalf("ListMeetings: %v", err)
	}

	if svc.gotLimit != 7 || svc.gotUserID != userID {
		t.Errorf("в сервис ушло limit=%d user_id=%s", svc.gotLimit, svc.gotUserID)
	}
	if len(response.GetMeetings()) != 1 || response.GetMeetings()[0].GetSummaryPreview() != "итоги" {
		t.Errorf("ответ = %v", response.GetMeetings())
	}
}

func TestNotFoundBecomesCode(t *testing.T) {
	client := clientFor(t, &fakeService{err: domain.ErrNotFound}, nil)

	_, err := client.GetStatus(context.Background(), &meetingv1.GetStatusRequest{
		UserId:    uuid.New().String(),
		MeetingId: uuid.New().String(),
	})
	if status.Code(err) != codes.NotFound {
		t.Fatalf("код = %s, ожидался NotFound", status.Code(err))
	}
}

// «Ещё обрабатывается» — отдельный код и префикс: клиент по ним
// восстанавливает ErrNotReady и показывает подсказку, а не «не найдено».
func TestNotReadyBecomesFailedPrecondition(t *testing.T) {
	client := clientFor(t, &fakeService{err: service.ErrNotReady}, nil)

	_, err := client.GetSummary(context.Background(), &meetingv1.GetSummaryRequest{
		UserId:    uuid.New().String(),
		MeetingId: uuid.New().String(),
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("код = %s, ожидался FailedPrecondition", status.Code(err))
	}
}

func TestValidationBecomesInvalidArgument(t *testing.T) {
	client := clientFor(t, &fakeService{}, nil)

	_, err := client.GetStatus(context.Background(), &meetingv1.GetStatusRequest{
		UserId:    "не-uuid",
		MeetingId: uuid.New().String(),
	})
	if status.Code(err) != codes.InvalidArgument {
		t.Fatalf("код = %s, ожидался InvalidArgument", status.Code(err))
	}
}

func TestInternalErrorDoesNotLeakDetails(t *testing.T) {
	client := clientFor(t, &fakeService{err: errors.New("пароль базы: secret")}, nil)

	_, err := client.Stats(context.Background(), &meetingv1.StatsRequest{UserId: uuid.New().String()})
	if status.Code(err) != codes.Internal {
		t.Fatalf("код = %s, ожидался Internal", status.Code(err))
	}
	if status.Convert(err).Message() != "внутренняя ошибка сервера" {
		t.Errorf("текст ошибки раскрывает детали: %q", status.Convert(err).Message())
	}
}

func TestRetryReportsAlreadyPending(t *testing.T) {
	svc := &fakeService{retry: RetryResult{
		Meeting:        domain.Meeting{ID: uuid.New(), Status: domain.StatusCreated},
		AlreadyPending: true,
	}}
	client := clientFor(t, svc, nil)

	response, err := client.Retry(context.Background(), &meetingv1.RetryRequest{
		UserId:    uuid.New().String(),
		MeetingId: uuid.New().String(),
	})
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if !response.GetAlreadyPending() {
		t.Error("already_pending не передан")
	}
}

func TestDeleteMeeting(t *testing.T) {
	svc := &fakeService{}
	client := clientFor(t, svc, nil)

	meetingID := uuid.New()
	if _, err := client.DeleteMeeting(context.Background(), &meetingv1.DeleteMeetingRequest{
		UserId:    uuid.New().String(),
		MeetingId: meetingID.String(),
	}); err != nil {
		t.Fatalf("DeleteMeeting: %v", err)
	}
	if !svc.deletedOK || svc.gotDeleted != meetingID {
		t.Errorf("удалено %s, deleted=%v", svc.gotDeleted, svc.deletedOK)
	}
}

// Статусы в ответе идут в порядке жизненного цикла, а не в порядке map.
func TestStatsOrdersStatuses(t *testing.T) {
	svc := &fakeService{stats: domain.Stats{
		Total: 3,
		ByStatus: map[domain.Status]int{
			domain.StatusFailed:    1,
			domain.StatusCompleted: 2,
		},
		Questions: 1,
	}}
	client := clientFor(t, svc, nil)

	response, err := client.Stats(context.Background(), &meetingv1.StatsRequest{UserId: uuid.New().String()})
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	if len(response.GetByStatus()) != 2 {
		t.Fatalf("статусов = %d", len(response.GetByStatus()))
	}
	// Completed идёт раньше Failed в жизненном цикле.
	if response.GetByStatus()[0].GetStatus() != meetingv1.Status_STATUS_COMPLETED {
		t.Errorf("первый статус = %s, ожидался COMPLETED", response.GetByStatus()[0].GetStatus())
	}
}

func TestAskPassesQuestion(t *testing.T) {
	svc := &fakeService{text: "ответ"}
	client := clientFor(t, svc, nil)

	response, err := client.Ask(context.Background(), &meetingv1.AskRequest{
		UserId:    uuid.New().String(),
		MeetingId: uuid.New().String(),
		Question:  "Когда релиз?",
	})
	if err != nil {
		t.Fatalf("Ask: %v", err)
	}
	if response.GetAnswer() != "ответ" || svc.gotQuestion != "Когда релиз?" {
		t.Errorf("ответ = %q, вопрос = %q", response.GetAnswer(), svc.gotQuestion)
	}
}
