package remote_test

import (
	"context"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	grpclib "google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/test/bufconn"

	"github.com/google/uuid"

	"github.com/subtotalstew/meeting-assistant/internal/api/grpc"
	"github.com/subtotalstew/meeting-assistant/internal/api/proto/meetingv1"
	"github.com/subtotalstew/meeting-assistant/internal/client/remote"
	"github.com/subtotalstew/meeting-assistant/internal/domain"
	"github.com/subtotalstew/meeting-assistant/internal/service"
)

// fakeService — сценарии для контрактного теста; фейк описывает только то,
// что проверяет тест.
type fakeService struct {
	meeting domain.Meeting
	stats   domain.Stats
}

func (f *fakeService) EnsureUser(_ context.Context, externalID string) (domain.User, error) {
	return domain.User{ID: uuid.New(), ExternalID: externalID, CreatedAt: time.Now()}, nil
}

func (f *fakeService) LoadMeeting(_ context.Context, userID uuid.UUID, _ string) (domain.Meeting, error) {
	f.meeting = domain.Meeting{
		ID:        uuid.New(),
		UserID:    userID,
		Title:     "Итоги спринта",
		FileName:  "sprint.ogg",
		Status:    domain.StatusCreated,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}
	return f.meeting, nil
}

func (f *fakeService) ListMeetings(context.Context, uuid.UUID, int) ([]domain.MeetingItem, error) {
	return []domain.MeetingItem{{Meeting: f.meeting, SummaryPreview: "итоги"}}, nil
}

func (f *fakeService) Status(_ context.Context, _ uuid.UUID, _ uuid.UUID) (grpc.MeetingStatus, error) {
	meeting := f.meeting
	if meeting.ID == uuid.Nil {
		meeting = domain.Meeting{ID: uuid.New(), Status: domain.StatusCreated, FileName: "sprint.ogg"}
	}

	return grpc.MeetingStatus{
		Meeting: meeting,
		Task: domain.Task{
			ID:        uuid.New(),
			MeetingID: meeting.ID,
			Status:    domain.StatusCreated,
			Attempts:  1,
		},
	}, nil
}

func (f *fakeService) Transcription(context.Context, uuid.UUID, uuid.UUID) (domain.Transcription, error) {
	return domain.Transcription{MeetingID: f.meeting.ID, Text: "текст", Language: "ru", Provider: "whisper"}, nil
}

func (f *fakeService) Summary(context.Context, uuid.UUID, uuid.UUID) (domain.Summary, error) {
	return domain.Summary{MeetingID: f.meeting.ID, Text: "выжимка", Provider: "llamacpp"}, nil
}

func (f *fakeService) Search(context.Context, uuid.UUID, string) ([]domain.SearchHit, error) {
	return []domain.SearchHit{{
		MeetingID: f.meeting.ID,
		Title:     "Итоги спринта",
		Status:    domain.StatusCompleted,
		CreatedAt: time.Now(),
		Snippet:   "<<релиз>>",
	}}, nil
}

func (f *fakeService) Ask(context.Context, uuid.UUID, uuid.UUID, string) (string, error) {
	return "ответ", nil
}

func (f *fakeService) Retry(context.Context, uuid.UUID, uuid.UUID) (grpc.RetryResult, error) {
	return grpc.RetryResult{Meeting: f.meeting, AlreadyPending: true}, nil
}

func (f *fakeService) DeleteMeeting(context.Context, uuid.UUID, uuid.UUID) error {
	return nil
}

func (f *fakeService) Stats(context.Context, uuid.UUID) (domain.Stats, error) {
	return f.stats, nil
}

// failingService возвращает заданную ошибку из всех методов.
type failingService struct {
	fakeService
	err error
}

func (f *failingService) EnsureUser(context.Context, string) (domain.User, error) {
	return domain.User{}, f.err
}

func (f *failingService) Summary(context.Context, uuid.UUID, uuid.UUID) (domain.Summary, error) {
	return domain.Summary{}, f.err
}

// memoryUploader принимает файл без диска.
type memoryUploader struct{}

func (memoryUploader) Save(_ context.Context, fileName string, content io.Reader) (string, error) {
	if _, err := io.Copy(io.Discard, content); err != nil {
		return "", err
	}
	return "/uploads/" + fileName, nil
}

// newClient поднимает сервер на bufconn и подключает к нему клиент.
func newClient(t *testing.T, svc grpc.Service) *remote.Client {
	t.Helper()

	listener := bufconn.Listen(1 << 20)
	server := grpclib.NewServer()
	meetingv1.RegisterMeetingServiceServer(server, grpc.NewServer(svc, grpc.Config{Uploader: memoryUploader{}}))

	go func() {
		_ = server.Serve(listener)
	}()
	t.Cleanup(server.Stop)

	client, err := remote.New("passthrough:///bufconn",
		grpclib.WithContextDialer(func(context.Context, string) (net.Conn, error) {
			return listener.Dial()
		}),
		grpclib.WithTransportCredentials(insecure.NewCredentials()),
	)
	if err != nil {
		t.Fatalf("создание клиента: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })

	return client
}

func TestContractEnsureUserAndStatus(t *testing.T) {
	client := newClient(t, &fakeService{})
	ctx := context.Background()

	user, err := client.EnsureUser(ctx, "alice")
	if err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}

	status, err := client.Status(ctx, user.ID, uuid.New())
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	if status.Meeting.Status != domain.StatusCreated || status.Task.Attempts != 1 {
		t.Errorf("статус = %+v", status)
	}
}

func TestContractLoadMeeting(t *testing.T) {
	client := newClient(t, &fakeService{})
	ctx := context.Background()

	user, err := client.EnsureUser(ctx, "alice")
	if err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}

	path := filepath.Join(t.TempDir(), "meeting.ogg")
	if err := os.WriteFile(path, []byte("аудио"), 0o600); err != nil {
		t.Fatalf("подготовка файла: %v", err)
	}

	meeting, err := client.LoadMeeting(ctx, user.ID, path)
	if err != nil {
		t.Fatalf("LoadMeeting: %v", err)
	}
	if meeting.FileName != "sprint.ogg" {
		t.Errorf("file_name = %q", meeting.FileName)
	}
}

func TestContractSearchAndStats(t *testing.T) {
	client := newClient(t, &fakeService{stats: domain.Stats{
		Total:     1,
		ByStatus:  map[domain.Status]int{domain.StatusCompleted: 1},
		Questions: 2,
	}})
	ctx := context.Background()

	user, err := client.EnsureUser(ctx, "alice")
	if err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}

	hits, err := client.Search(ctx, user.ID, "релиз")
	if err != nil {
		t.Fatalf("Search: %v", err)
	}
	if len(hits) != 1 || hits[0].Snippet != "<<релиз>>" {
		t.Errorf("hits = %+v", hits)
	}

	stats, err := client.Stats(ctx, user.ID)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}
	if stats.Total != 1 || stats.ByStatus[domain.StatusCompleted] != 1 || stats.Questions != 2 {
		t.Errorf("stats = %+v", stats)
	}
}

func TestContractRetryAlreadyPending(t *testing.T) {
	client := newClient(t, &fakeService{})

	user, err := client.EnsureUser(context.Background(), "alice")
	if err != nil {
		t.Fatalf("EnsureUser: %v", err)
	}

	result, err := client.Retry(context.Background(), user.ID, uuid.New())
	if err != nil {
		t.Fatalf("Retry: %v", err)
	}
	if !result.AlreadyPending {
		t.Error("already_pending не дошёл до клиента")
	}
}

// Доменные ошибки восстанавливаются на клиенте: CLI проверяет их errors.Is.
func TestContractNotFoundRestoresDomainError(t *testing.T) {
	client := newClient(t, &failingService{err: domain.ErrNotFound})

	_, err := client.Summary(context.Background(), uuid.New(), uuid.New())
	if !errors.Is(err, domain.ErrNotFound) {
		t.Fatalf("ожидалась domain.ErrNotFound, получено: %v", err)
	}
}

// «Ещё обрабатывается» приходит отдельной ошибкой, а не как «не найдено».
func TestContractNotReadyRestoresClientError(t *testing.T) {
	client := newClient(t, &failingService{err: service.ErrNotReady})

	_, err := client.Summary(context.Background(), uuid.New(), uuid.New())
	if !errors.Is(err, remote.ErrNotReady) {
		t.Fatalf("ожидалась remote.ErrNotReady, получено: %v", err)
	}
}
