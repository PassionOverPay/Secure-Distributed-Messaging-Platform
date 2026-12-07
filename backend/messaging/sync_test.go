package messaging

import (
	"context"
	"errors"
	"reflect"
	"testing"
)

const (
	syncTestUserID         = "00000000-0000-4000-8000-000000000001"
	syncTestDeviceID       = "00000000-0000-4000-8000-000000000002"
	syncTestConversationID = "00000000-0000-4000-8000-000000000003"
	syncTestMessageID      = "00000000-0000-4000-8000-000000000004"
)

func TestSyncValidatesAndForwardsPerConversationCursor(t *testing.T) {
	repository := &recordingSyncRepository{
		page: SyncPage{Messages: []SyncMessage{}, NextCursor: 5},
	}
	service := NewSyncService(repository)
	sender := Sender{UserID: syncTestUserID, DeviceID: syncTestDeviceID}

	page, err := service.Sync(context.Background(), sender, syncTestConversationID, 5, 25)
	if err != nil {
		t.Fatal("sync messages:", err)
	}
	if page.NextCursor != 5 || repository.syncCalls != 1 ||
		repository.userID != sender.UserID || repository.deviceID != sender.DeviceID ||
		repository.conversationID != syncTestConversationID ||
		repository.afterSequence != 5 || repository.limit != 25 {
		t.Fatalf("sync page/repository args = %+v / %+v", page, repository)
	}

	for _, test := range []struct {
		name           string
		conversationID string
		afterSequence  int64
		limit          int
	}{
		{name: "negative cursor", conversationID: syncTestConversationID, afterSequence: -1, limit: 1},
		{name: "zero limit", conversationID: syncTestConversationID, afterSequence: 0, limit: 0},
		{name: "limit too large", conversationID: syncTestConversationID, afterSequence: 0, limit: MaxSyncPageSize + 1},
		{name: "invalid conversation ID", conversationID: "invalid", afterSequence: 0, limit: 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := service.Sync(
				context.Background(), sender, test.conversationID, test.afterSequence, test.limit,
			)
			if !errors.Is(err, ErrInvalidSyncRequest) {
				t.Fatalf("Sync() error = %v, want %v", err, ErrInvalidSyncRequest)
			}
		})
	}
	if repository.syncCalls != 1 {
		t.Fatalf("repository sync calls = %d, want 1 after invalid requests", repository.syncCalls)
	}
}

func TestAcknowledgeValidatesAndNormalizesMessageIDs(t *testing.T) {
	repository := &recordingSyncRepository{
		acknowledgement: AcknowledgementResult{
			AcknowledgedCount:      1,
			AcknowledgedMessageIDs: []string{syncTestMessageID},
		},
	}
	service := NewSyncService(repository)
	sender := Sender{UserID: syncTestUserID, DeviceID: syncTestDeviceID}
	upperMessageID := "00000000-0000-4000-8000-00000000000A"

	result, err := service.Acknowledge(
		context.Background(),
		sender,
		syncTestConversationID,
		[]string{upperMessageID},
	)
	if err != nil {
		t.Fatal("acknowledge message:", err)
	}
	if result.AcknowledgedCount != 1 || repository.acknowledgeCalls != 1 ||
		repository.userID != sender.UserID || repository.deviceID != sender.DeviceID ||
		repository.conversationID != syncTestConversationID ||
		!reflect.DeepEqual(repository.messageIDs, []string{"00000000-0000-4000-8000-00000000000a"}) {
		t.Fatalf("acknowledgement/repository args = %+v / %+v", result, repository)
	}

	for _, messageIDs := range [][]string{
		nil,
		{"invalid"},
		{syncTestMessageID, syncTestMessageID},
		make([]string, MaxAcknowledgementBatchSize+1),
	} {
		_, err := service.Acknowledge(
			context.Background(), sender, syncTestConversationID, messageIDs,
		)
		if !errors.Is(err, ErrInvalidAcknowledgement) {
			t.Errorf("Acknowledge(%v) error = %v, want %v",
				messageIDs, err, ErrInvalidAcknowledgement)
		}
	}
	if repository.acknowledgeCalls != 1 {
		t.Fatalf("repository acknowledgement calls = %d, want 1", repository.acknowledgeCalls)
	}
}

type recordingSyncRepository struct {
	page             SyncPage
	acknowledgement  AcknowledgementResult
	syncCalls        int
	acknowledgeCalls int
	userID           string
	deviceID         string
	conversationID   string
	afterSequence    int64
	limit            int
	messageIDs       []string
}

func (r *recordingSyncRepository) SyncMessages(
	_ context.Context,
	userID, deviceID, conversationID string,
	afterSequence int64,
	limit int,
) (SyncPage, error) {
	r.syncCalls++
	r.userID = userID
	r.deviceID = deviceID
	r.conversationID = conversationID
	r.afterSequence = afterSequence
	r.limit = limit
	return r.page, nil
}

func (r *recordingSyncRepository) AcknowledgeMessages(
	_ context.Context,
	userID, deviceID, conversationID string,
	messageIDs []string,
) (AcknowledgementResult, error) {
	r.acknowledgeCalls++
	r.userID = userID
	r.deviceID = deviceID
	r.conversationID = conversationID
	r.messageIDs = append([]string(nil), messageIDs...)
	return r.acknowledgement, nil
}
