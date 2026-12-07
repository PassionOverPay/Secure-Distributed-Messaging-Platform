package conversations

import (
	"context"
	"errors"
	"reflect"
	"strings"
	"testing"
)

const (
	testCreatorID     = "00000000-0000-4000-8000-000000000001"
	testParticipantID = "00000000-0000-4000-8000-000000000002"
)

func TestCreateNormalizesParticipantIDs(t *testing.T) {
	repository := &recordingRepository{}
	service := NewService(repository)
	participantID := "00000000-0000-4000-8000-0000000000AA"

	_, err := service.Create(context.Background(), testCreatorID, CreateRequest{
		Type:           TypeDirect,
		ParticipantIDs: []string{participantID},
	})
	if err != nil {
		t.Fatal("create direct conversation:", err)
	}
	if repository.createCalls != 1 || repository.creatorID != testCreatorID ||
		repository.conversationType != TypeDirect ||
		!reflect.DeepEqual(repository.participantIDs, []string{"00000000-0000-4000-8000-0000000000aa"}) {
		t.Fatalf("repository received creator=%q type=%q participants=%v calls=%d",
			repository.creatorID, repository.conversationType, repository.participantIDs, repository.createCalls)
	}
}

func TestCreateRejectsInvalidMembershipRequestsBeforeRepository(t *testing.T) {
	tests := []struct {
		name    string
		request CreateRequest
	}{
		{
			name:    "unsupported type",
			request: CreateRequest{Type: "private", ParticipantIDs: []string{testParticipantID}},
		},
		{
			name:    "direct conversation without exactly one participant",
			request: CreateRequest{Type: TypeDirect},
		},
		{
			name: "direct conversation with too many participants",
			request: CreateRequest{
				Type:           TypeDirect,
				ParticipantIDs: []string{testParticipantID, "00000000-0000-4000-8000-000000000003"},
			},
		},
		{
			name:    "group without another member",
			request: CreateRequest{Type: TypeGroup},
		},
		{
			name:    "malformed participant ID",
			request: CreateRequest{Type: TypeDirect, ParticipantIDs: []string{"not-a-uuid"}},
		},
		{
			name:    "creator included as participant",
			request: CreateRequest{Type: TypeGroup, ParticipantIDs: []string{testCreatorID}},
		},
		{
			name: "duplicate participant",
			request: CreateRequest{
				Type:           TypeGroup,
				ParticipantIDs: []string{testParticipantID, testParticipantID},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			repository := &recordingRepository{}
			_, err := NewService(repository).Create(context.Background(), testCreatorID, test.request)
			if !errors.Is(err, ErrInvalidRequest) {
				t.Fatalf("Create() error = %v, want %v", err, ErrInvalidRequest)
			}
			if repository.createCalls != 0 {
				t.Fatalf("repository called %d times for invalid request", repository.createCalls)
			}
		})
	}
}

func TestListAndGetValidateUUIDs(t *testing.T) {
	repository := &recordingRepository{}
	service := NewService(repository)
	if _, err := service.List(context.Background(), "invalid"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("List() error = %v, want %v", err, ErrInvalidRequest)
	}
	if _, err := service.Get(context.Background(), testCreatorID, "invalid"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("Get() error = %v, want %v", err, ErrInvalidRequest)
	}
	if _, err := service.GetDirectKeyDirectory(context.Background(), testCreatorID, "invalid"); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("GetDirectKeyDirectory() error = %v, want %v", err, ErrInvalidRequest)
	}
	if repository.listCalls != 0 || repository.getCalls != 0 || repository.keyDirectoryCalls != 0 {
		t.Fatalf("repository list/get/key calls = %d/%d/%d, want 0/0/0",
			repository.listCalls, repository.getCalls, repository.keyDirectoryCalls)
	}
}

func TestGetDirectKeyDirectoryValidatesAndNormalizesIDs(t *testing.T) {
	repository := &recordingRepository{}
	expected := KeyDirectory{ConversationID: testParticipantID}
	repository.keyDirectory = expected

	directory, err := NewService(repository).GetDirectKeyDirectory(
		context.Background(),
		strings.ToUpper(testCreatorID),
		strings.ToUpper(testParticipantID),
	)
	if err != nil {
		t.Fatal("GetDirectKeyDirectory() failed:", err)
	}
	if directory != expected || repository.keyDirectoryCalls != 1 ||
		repository.keyDirectoryUserID != testCreatorID ||
		repository.keyDirectoryConversationID != testParticipantID {
		t.Fatalf("directory/repository arguments = %+v/%q/%q/%d",
			directory, repository.keyDirectoryUserID,
			repository.keyDirectoryConversationID, repository.keyDirectoryCalls)
	}
}

type recordingRepository struct {
	createCalls                int
	listCalls                  int
	getCalls                   int
	keyDirectoryCalls          int
	creatorID                  string
	conversationType           string
	participantIDs             []string
	keyDirectory               KeyDirectory
	keyDirectoryUserID         string
	keyDirectoryConversationID string
}

func (r *recordingRepository) Create(
	_ context.Context,
	creatorID, conversationType string,
	participantIDs []string,
) (Conversation, error) {
	r.createCalls++
	r.creatorID = creatorID
	r.conversationType = conversationType
	r.participantIDs = append([]string(nil), participantIDs...)
	return Conversation{}, nil
}

func (r *recordingRepository) List(context.Context, string) ([]Conversation, error) {
	r.listCalls++
	return []Conversation{}, nil
}

func (r *recordingRepository) Get(context.Context, string, string) (Conversation, error) {
	r.getCalls++
	return Conversation{}, nil
}

func (r *recordingRepository) GetDirectKeyDirectory(
	_ context.Context,
	userID, conversationID string,
) (KeyDirectory, error) {
	r.keyDirectoryCalls++
	r.keyDirectoryUserID = userID
	r.keyDirectoryConversationID = conversationID
	return r.keyDirectory, nil
}
