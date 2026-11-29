package grpc

import (
	"context"
	"io"

	"github.com/google/uuid"

	"github.com/subtotalstew/meeting-assistant/internal/domain"
)

// fakeService реализует Service: тест задаёт только нужное поведение.
type fakeService struct {
	err error

	gotUserID   uuid.UUID
	gotLimit    int
	gotPath     string
	gotQuery    string
	gotQuestion string
	gotDeleted  uuid.UUID

	meeting   domain.Meeting
	status    MeetingStatus
	meetings  []domain.MeetingItem
	hits      []domain.SearchHit
	retry     RetryResult
	text      string
	transcr   domain.Transcription
	summary   domain.Summary
	stats     domain.Stats
	deletedOK bool
}

func (f *fakeService) EnsureUser(_ context.Context, externalID string) (domain.User, error) {
	if f.err != nil {
		return domain.User{}, f.err
	}
	return domain.User{ID: uuid.New(), ExternalID: externalID}, nil
}

func (f *fakeService) LoadMeeting(_ context.Context, userID uuid.UUID, path string) (domain.Meeting, error) {
	if f.err != nil {
		return domain.Meeting{}, f.err
	}
	f.gotUserID, f.gotPath = userID, path

	meeting := f.meeting
	if meeting.ID == uuid.Nil {
		meeting = domain.Meeting{
			ID:       uuid.New(),
			UserID:   userID,
			FileName: "meeting.ogg",
			Status:   domain.StatusCreated,
		}
	}
	return meeting, nil
}

func (f *fakeService) ListMeetings(_ context.Context, userID uuid.UUID, limit int) ([]domain.MeetingItem, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.gotUserID, f.gotLimit = userID, limit
	return f.meetings, nil
}

func (f *fakeService) Status(_ context.Context, userID, _ uuid.UUID) (MeetingStatus, error) {
	if f.err != nil {
		return MeetingStatus{}, f.err
	}
	f.gotUserID = userID
	return f.status, nil
}

func (f *fakeService) Transcription(context.Context, uuid.UUID, uuid.UUID) (domain.Transcription, error) {
	if f.err != nil {
		return domain.Transcription{}, f.err
	}
	return f.transcr, nil
}

func (f *fakeService) Summary(context.Context, uuid.UUID, uuid.UUID) (domain.Summary, error) {
	if f.err != nil {
		return domain.Summary{}, f.err
	}
	return f.summary, nil
}

func (f *fakeService) Search(_ context.Context, userID uuid.UUID, query string) ([]domain.SearchHit, error) {
	if f.err != nil {
		return nil, f.err
	}
	f.gotUserID, f.gotQuery = userID, query
	return f.hits, nil
}

func (f *fakeService) Ask(_ context.Context, _ uuid.UUID, _ uuid.UUID, question string) (string, error) {
	if f.err != nil {
		return "", f.err
	}
	f.gotQuestion = question
	return f.text, nil
}

func (f *fakeService) Retry(context.Context, uuid.UUID, uuid.UUID) (RetryResult, error) {
	if f.err != nil {
		return RetryResult{}, f.err
	}
	return f.retry, nil
}

func (f *fakeService) DeleteMeeting(_ context.Context, _ uuid.UUID, meetingID uuid.UUID) error {
	if f.err != nil {
		return f.err
	}
	f.gotDeleted = meetingID
	f.deletedOK = true
	return nil
}

func (f *fakeService) Stats(_ context.Context, userID uuid.UUID) (domain.Stats, error) {
	if f.err != nil {
		return domain.Stats{}, f.err
	}
	f.gotUserID = userID
	return f.stats, nil
}

// memoryUploader не пишет на диск: запоминает имя и содержимое.
type memoryUploader struct {
	name    string
	content string
	err     error
}

func (u *memoryUploader) Save(_ context.Context, fileName string, content io.Reader) (string, error) {
	if u.err != nil {
		return "", u.err
	}

	data, err := io.ReadAll(content)
	if err != nil {
		return "", err
	}

	u.name = fileName
	u.content = string(data)
	return "/uploads/" + fileName, nil
}
