package grpc

import (
	"time"

	"github.com/subtotalstew/meeting-assistant/internal/api/proto/meetingv1"
	"github.com/subtotalstew/meeting-assistant/internal/domain"
)

// codesNotReadyMessage — сообщение сервера для «материалы ещё не готовы».
// Клиент узнаёт этот случай по коду FailedPrecondition вместе с префиксом.
const codesNotReadyMessage = "материалы встречи ещё не готовы"

// statusToProto — соответствие доменных статусов статусам protobuf.
var statusToProto = map[domain.Status]meetingv1.Status{
	domain.StatusCreated:     meetingv1.Status_STATUS_CREATED,
	domain.StatusProcessing:  meetingv1.Status_STATUS_PROCESSING,
	domain.StatusTranscribed: meetingv1.Status_STATUS_TRANSCRIBED,
	domain.StatusSummarized:  meetingv1.Status_STATUS_SUMMARIZED,
	domain.StatusCompleted:   meetingv1.Status_STATUS_COMPLETED,
	domain.StatusFailed:      meetingv1.Status_STATUS_FAILED,
}

// statusFromProto — обратное соответствие для клиента.
var statusFromProto = map[meetingv1.Status]domain.Status{
	meetingv1.Status_STATUS_CREATED:     domain.StatusCreated,
	meetingv1.Status_STATUS_PROCESSING:  domain.StatusProcessing,
	meetingv1.Status_STATUS_TRANSCRIBED: domain.StatusTranscribed,
	meetingv1.Status_STATUS_SUMMARIZED:  domain.StatusSummarized,
	meetingv1.Status_STATUS_COMPLETED:   domain.StatusCompleted,
	meetingv1.Status_STATUS_FAILED:      domain.StatusFailed,
}

// toProtoStatus переводит доменный статус в protobuf.
func toProtoStatus(status domain.Status) meetingv1.Status {
	if value, ok := statusToProto[status]; ok {
		return value
	}
	return meetingv1.Status_STATUS_UNSPECIFIED
}

// FromProtoStatus — экспортированная версия для клиента.
func FromProtoStatus(status meetingv1.Status) domain.Status {
	if value, ok := statusFromProto[status]; ok {
		return value
	}
	return domain.Status("")
}

// newUser переводит пользователя в protobuf.
func newUser(user domain.User) *meetingv1.User {
	return &meetingv1.User{
		Id:         user.ID.String(),
		ExternalId: user.ExternalID,
		CreatedAt:  formatTime(user.CreatedAt),
	}
}

// newMeeting переводит встречу в protobuf.
//
// SourcePath не передаётся: это путь на сервере, клиенту он не нужен.
func newMeeting(meeting domain.Meeting) *meetingv1.Meeting {
	return &meetingv1.Meeting{
		Id:        meeting.ID.String(),
		UserId:    meeting.UserID.String(),
		Title:     meeting.Title,
		FileName:  meeting.FileName,
		Status:    toProtoStatus(meeting.Status),
		Error:     meeting.Error,
		CreatedAt: formatTime(meeting.CreatedAt),
		UpdatedAt: formatTime(meeting.UpdatedAt),
	}
}

// newTask переводит задачу в protobuf.
func newTask(task domain.Task) *meetingv1.Task {
	return &meetingv1.Task{
		Id:         task.ID.String(),
		MeetingId:  task.MeetingID.String(),
		Status:     toProtoStatus(task.Status),
		Attempts:   int32(task.Attempts),
		Error:      task.Error,
		StartedAt:  formatOptionalTime(task.StartedAt),
		FinishedAt: formatOptionalTime(task.FinishedAt),
		CreatedAt:  formatTime(task.CreatedAt),
		UpdatedAt:  formatTime(task.UpdatedAt),
	}
}

// formatTime переводит время в RFC3339 (UTC), пустое время — пустая строка.
//
// Строка вместо google.protobuf.Timestamp выбрана осознанно: клиент и сервер
// оба на Go, а формат уже используется в выводе CLI и в JSON-режиме.
func formatTime(value time.Time) string {
	if value.IsZero() {
		return ""
	}
	return value.UTC().Format(time.RFC3339Nano)
}

// formatOptionalTime форматирует необязательное время.
func formatOptionalTime(value *time.Time) string {
	if value == nil {
		return ""
	}
	return formatTime(*value)
}
