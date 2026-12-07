package main

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/postgres"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/rabbitmq"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/realtime"
)

const (
	testOutboxEventID = "00000000-0000-4000-8000-000000000001"
	testMessageID     = "00000000-0000-4000-8000-000000000002"
	testConversation  = "00000000-0000-4000-8000-000000000003"
	testRecipient     = "00000000-0000-4000-8000-000000000004"
	testUserID        = "00000000-0000-4000-8000-000000000005"
	testSenderID      = "00000000-0000-4000-8000-000000000006"
	testClientMsgID   = "00000000-0000-4000-8000-000000000007"
)

type fakeMessageDeliveryStore struct {
	claim           postgres.MessageDeliveryClaim
	claimErr        error
	recordErr       error
	completeErr     error
	releaseErr      error
	claimedEvent    postgres.MessageCreatedEvent
	acceptedDevices []string
	completed       bool
	released        bool
}

func (s *fakeMessageDeliveryStore) ClaimMessageCreated(
	_ context.Context,
	event postgres.MessageCreatedEvent,
	_ time.Duration,
) (postgres.MessageDeliveryClaim, error) {
	s.claimedEvent = event
	return s.claim, s.claimErr
}

func (s *fakeMessageDeliveryStore) RecordQueueAcceptance(
	_ context.Context,
	_, _, _, deviceID string,
) error {
	if s.recordErr != nil {
		return s.recordErr
	}
	s.acceptedDevices = append(s.acceptedDevices, deviceID)
	return nil
}

func (s *fakeMessageDeliveryStore) CompleteMessageCreated(context.Context, string, string) error {
	if s.completeErr != nil {
		return s.completeErr
	}
	s.completed = true
	return nil
}

func (s *fakeMessageDeliveryStore) ReleaseMessageCreated(context.Context, string, string) error {
	s.released = true
	return s.releaseErr
}

type fakeDeviceMessageSender struct {
	err       map[string]error
	userIDs   []string
	deviceIDs []string
	events    []realtime.Envelope
}

func (s *fakeDeviceMessageSender) SendToDevice(
	userID, deviceID string,
	event realtime.Envelope,
) error {
	s.userIDs = append(s.userIDs, userID)
	s.deviceIDs = append(s.deviceIDs, deviceID)
	s.events = append(s.events, event)
	return s.err[deviceID]
}

func TestMessageDeliveryDispatcherQueuesEncryptedMessageForOnlineDevice(t *testing.T) {
	store := testDeliveryStore()
	sender := &fakeDeviceMessageSender{err: map[string]error{}}
	dispatcher, err := newMessageDeliveryDispatcher(store, sender)
	if err != nil {
		t.Fatal(err)
	}

	if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err != nil {
		t.Fatalf("Handle() error = %v", err)
	}
	if !reflect.DeepEqual(sender.deviceIDs, []string{testRecipient}) ||
		!reflect.DeepEqual(sender.userIDs, []string{testUserID}) {
		t.Fatalf("SendToDevice targets = %v/%v", sender.userIDs, sender.deviceIDs)
	}
	if len(sender.events) != 1 || sender.events[0].Type != "message.created" ||
		sender.events[0].ID != testMessageID {
		t.Fatalf("WebSocket event = %+v", sender.events)
	}
	var payload websocketMessagePayload
	if err := json.Unmarshal(sender.events[0].Payload, &payload); err != nil {
		t.Fatal("decode WebSocket message payload:", err)
	}
	if payload.ID != testMessageID || payload.ConversationID != testConversation ||
		string(payload.Ciphertext) != "opaque-ciphertext" {
		t.Fatalf("delivered payload = %+v", payload)
	}
	if store.claimedEvent.OutboxEventID != testOutboxEventID ||
		!reflect.DeepEqual(store.acceptedDevices, []string{testRecipient}) ||
		!store.completed || store.released {
		t.Fatalf("delivery store state = %+v", store)
	}
}

func TestMessageDeliveryDispatcherRejectsMalformedAndUnsupportedEvents(t *testing.T) {
	tests := []struct {
		name    string
		event   rabbitmq.OutboxEnvelope
		wantErr error
	}{
		{
			name:    "malformed payload",
			event:   rabbitmq.OutboxEnvelope{OutboxEventID: testOutboxEventID, EventType: "message.created", AggregateID: testMessageID, Payload: []byte(`{"message_id":`)},
			wantErr: rabbitmq.ErrInvalidOutboxEnvelope,
		},
		{
			name:    "unsupported type",
			event:   rabbitmq.OutboxEnvelope{OutboxEventID: testOutboxEventID, EventType: "message.deleted", AggregateID: testMessageID, Payload: []byte(`{}`)},
			wantErr: rabbitmq.ErrUnsupportedOutboxEvent,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := testDeliveryStore()
			sender := &fakeDeviceMessageSender{err: map[string]error{}}
			dispatcher, err := newMessageDeliveryDispatcher(store, sender)
			if err != nil {
				t.Fatal(err)
			}
			if err := dispatcher.Handle(context.Background(), test.event); !errors.Is(err, test.wantErr) {
				t.Fatalf("Handle() error = %v, want %v", err, test.wantErr)
			}
			if store.claimedEvent.OutboxEventID != "" || len(sender.events) != 0 {
				t.Fatal("invalid event reached database claim or WebSocket delivery")
			}
		})
	}
}

func TestMessageDeliveryDispatcherHandlesDuplicateAndOfflineDevices(t *testing.T) {
	t.Run("already processed event", func(t *testing.T) {
		store := testDeliveryStore()
		store.claim.AlreadyProcessed = true
		sender := &fakeDeviceMessageSender{err: map[string]error{}}
		dispatcher, _ := newMessageDeliveryDispatcher(store, sender)

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(sender.events) != 0 || store.completed || store.released {
			t.Fatal("duplicate processed event was dispatched again")
		}
	})

	t.Run("offline device", func(t *testing.T) {
		store := testDeliveryStore()
		sender := &fakeDeviceMessageSender{
			err: map[string]error{testRecipient: realtime.ErrConnectionNotFound},
		}
		dispatcher, _ := newMessageDeliveryDispatcher(store, sender)

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(sender.events) != 1 || len(store.acceptedDevices) != 0 || !store.completed {
			t.Fatal("offline device should remain pending while the event completes")
		}
	})

	t.Run("recorded queue acceptance may be repeated on event retry", func(t *testing.T) {
		store := testDeliveryStore()
		store.claim.Targets[0].AttemptCount = 1
		sender := &fakeDeviceMessageSender{err: map[string]error{}}
		dispatcher, _ := newMessageDeliveryDispatcher(store, sender)

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if !reflect.DeepEqual(sender.deviceIDs, []string{testRecipient}) ||
			!reflect.DeepEqual(store.acceptedDevices, []string{testRecipient}) || !store.completed {
			t.Fatal("previously queued device was not retried or event was not completed")
		}
	})

	t.Run("retry after queue acceptance persistence failure may duplicate", func(t *testing.T) {
		store := testDeliveryStore()
		store.recordErr = errors.New("injected persistence failure")
		sender := &fakeDeviceMessageSender{err: map[string]error{}}
		dispatcher, _ := newMessageDeliveryDispatcher(store, sender)

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err == nil {
			t.Fatal("Handle() succeeded despite queue acceptance persistence failure")
		}
		store.recordErr = nil
		store.claim.Targets[0].AttemptCount = 1

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err != nil {
			t.Fatalf("retry Handle() error = %v", err)
		}
		if !reflect.DeepEqual(sender.deviceIDs, []string{testRecipient, testRecipient}) ||
			!store.completed {
			t.Fatalf("retry did not provide at-least-once delivery: devices=%v completed=%t",
				sender.deviceIDs, store.completed)
		}
	})

	t.Run("retry after queue acceptance before event completion may duplicate", func(t *testing.T) {
		store := testDeliveryStore()
		store.completeErr = errors.New("injected completion failure")
		sender := &fakeDeviceMessageSender{err: map[string]error{}}
		dispatcher, _ := newMessageDeliveryDispatcher(store, sender)

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err == nil {
			t.Fatal("Handle() succeeded despite event completion failure")
		}
		store.completeErr = nil
		store.claim.Targets[0].AttemptCount = 1

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err != nil {
			t.Fatalf("retry Handle() error = %v", err)
		}
		if !reflect.DeepEqual(sender.deviceIDs, []string{testRecipient, testRecipient}) ||
			!store.completed {
			t.Fatalf("retry did not resend after incomplete inbox processing: devices=%v completed=%t",
				sender.deviceIDs, store.completed)
		}
	})

	t.Run("revoked target is not sent", func(t *testing.T) {
		store := testDeliveryStore()
		store.claim.Targets[0].Eligible = false
		sender := &fakeDeviceMessageSender{err: map[string]error{}}
		dispatcher, _ := newMessageDeliveryDispatcher(store, sender)

		if err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope()); err != nil {
			t.Fatalf("Handle() error = %v", err)
		}
		if len(sender.events) != 0 || len(store.acceptedDevices) != 0 || !store.completed {
			t.Fatal("revoked target was sent or event processing did not complete")
		}
	})
}

func TestMessageDeliveryDispatcherReleasesLeaseOnQueueOrDatabaseFailure(t *testing.T) {
	tests := []struct {
		name      string
		senderErr error
		recordErr error
		wantErr   error
	}{
		{
			name:      "websocket queue failure",
			senderErr: realtime.ErrSlowConsumer,
			wantErr:   realtime.ErrSlowConsumer,
		},
		{
			name:      "postgres update failure",
			recordErr: errors.New("injected database failure"),
			wantErr:   nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := testDeliveryStore()
			store.recordErr = test.recordErr
			sender := &fakeDeviceMessageSender{
				err: map[string]error{testRecipient: test.senderErr},
			}
			dispatcher, _ := newMessageDeliveryDispatcher(store, sender)
			err := dispatcher.Handle(context.Background(), testMessageCreatedEnvelope())
			if err == nil || (test.wantErr != nil && !errors.Is(err, test.wantErr)) {
				t.Fatalf("Handle() error = %v, want failure (sentinel %v)", err, test.wantErr)
			}
			if !store.released || store.completed {
				t.Fatalf("failed delivery lease state: released=%t completed=%t", store.released, store.completed)
			}
		})
	}
}

func testDeliveryStore() *fakeMessageDeliveryStore {
	return &fakeMessageDeliveryStore{
		claim: postgres.MessageDeliveryClaim{
			LeaseToken: "lease-token",
			Message: postgres.DeliveryMessage{
				ID:              testMessageID,
				ConversationID:  testConversation,
				ClientMessageID: testClientMsgID,
				SequenceNumber:  42,
				SenderUserID:    testUserID,
				SenderDeviceID:  testSenderID,
				MessageType:     "content",
				Ciphertext:      []byte("opaque-ciphertext"),
				ProtocolVersion: 1,
				CreatedAt:       time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC),
			},
			Targets: []postgres.MessageDeliveryTarget{{
				UserID:       testUserID,
				DeviceID:     testRecipient,
				AttemptCount: 0,
				Eligible:     true,
			}},
		},
	}
}

func testMessageCreatedEnvelope() rabbitmq.OutboxEnvelope {
	payload, _ := json.Marshal(messageCreatedPayload{
		MessageID:        testMessageID,
		ConversationID:   testConversation,
		SequenceNumber:   42,
		RecipientDevices: []string{testRecipient},
	})
	return rabbitmq.OutboxEnvelope{
		OutboxEventID: testOutboxEventID,
		EventType:     "message.created",
		AggregateID:   testMessageID,
		Payload:       payload,
	}
}
