package postgres

import (
	"context"
	"crypto/ecdh"
	"crypto/ed25519"
	"errors"
	"fmt"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/conversations"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

type ConversationRepository struct {
	pool *pgxpool.Pool
}

func NewConversationRepository(pool *pgxpool.Pool) *ConversationRepository {
	return &ConversationRepository{pool: pool}
}

func (r *ConversationRepository) Create(
	ctx context.Context,
	creatorID, conversationType string,
	participantIDs []string,
) (conversations.Conversation, error) {
	tx, err := r.pool.Begin(ctx)
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	memberIDs := make([]string, 0, len(participantIDs)+1)
	memberIDs = append(memberIDs, creatorID)
	memberIDs = append(memberIDs, participantIDs...)
	rows, err := tx.Query(ctx, `
		SELECT u.id::text
		FROM users AS u
		WHERE u.id::text = ANY($1::text[])
		  AND u.disabled_at IS NULL
		ORDER BY u.id
		FOR SHARE OF u
	`, memberIDs)
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	validUsers := 0
	for rows.Next() {
		var userID string
		if err := rows.Scan(&userID); err != nil {
			rows.Close()
			return conversations.Conversation{}, databaseConversationError(err)
		}
		validUsers++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return conversations.Conversation{}, databaseConversationError(err)
	}
	rows.Close()
	if validUsers != len(memberIDs) {
		return conversations.Conversation{}, conversations.ErrInvalidParticipants
	}

	conversation, err := scanConversation(tx.QueryRow(ctx, `
		INSERT INTO conversations (id, type, created_by)
		VALUES (gen_random_uuid(), $1, $2)
		RETURNING id::text, type, created_by::text, created_at, group_epoch, last_message_seq
	`, conversationType, creatorID))
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}

	result, err := tx.Exec(ctx, `
		INSERT INTO conversation_members (id, conversation_id, user_id, role)
		SELECT gen_random_uuid(), $1::uuid, member.user_id::uuid,
		       CASE WHEN member.user_id = $2 THEN 'owner' ELSE 'member' END
		FROM unnest($3::text[]) AS member(user_id)
	`, conversation.ID, creatorID, memberIDs)
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	if result.RowsAffected() != int64(len(memberIDs)) {
		return conversations.Conversation{}, databaseConversationError(
			fmt.Errorf("inserted %d memberships, expected %d", result.RowsAffected(), len(memberIDs)),
		)
	}
	conversation.Participants, err = listActiveParticipants(ctx, tx, conversation.ID)
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	return conversation, nil
}

func (r *ConversationRepository) List(
	ctx context.Context,
	userID string,
) ([]conversations.Conversation, error) {
	rows, err := r.pool.Query(ctx, `
		SELECT c.id::text, c.type, c.created_by::text, c.created_at,
		       c.group_epoch, c.last_message_seq,
		       member.user_id::text, member.role
		FROM conversations AS c
		JOIN conversation_members AS requester
		  ON requester.conversation_id = c.id
		 AND requester.user_id = $1 AND requester.left_at IS NULL
		JOIN conversation_members AS member
		  ON member.conversation_id = c.id AND member.left_at IS NULL
		ORDER BY c.created_at DESC, c.id, member.user_id
	`, userID)
	if err != nil {
		return nil, databaseConversationError(err)
	}
	defer rows.Close()

	result := make([]conversations.Conversation, 0)
	for rows.Next() {
		var (
			conversation conversations.Conversation
			participant  conversations.Participant
		)
		if err := rows.Scan(
			&conversation.ID,
			&conversation.Type,
			&conversation.CreatedBy,
			&conversation.CreatedAt,
			&conversation.GroupEpoch,
			&conversation.LastMessageSeq,
			&participant.UserID,
			&participant.Role,
		); err != nil {
			return nil, databaseConversationError(err)
		}
		if len(result) == 0 || result[len(result)-1].ID != conversation.ID {
			result = append(result, conversation)
		}
		last := &result[len(result)-1]
		last.Participants = append(last.Participants, participant)
	}
	if err := rows.Err(); err != nil {
		return nil, databaseConversationError(err)
	}
	return result, nil
}

func (r *ConversationRepository) Get(
	ctx context.Context,
	userID, conversationID string,
) (conversations.Conversation, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	conversation, err := scanConversation(tx.QueryRow(ctx, `
		SELECT id::text, type, created_by::text, created_at, group_epoch, last_message_seq
		FROM conversations
		WHERE id = $1
	`, conversationID))
	if errors.Is(err, pgx.ErrNoRows) {
		return conversations.Conversation{}, conversations.ErrNotFound
	}
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}

	var activeMember bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM conversation_members
			WHERE conversation_id = $1 AND user_id = $2 AND left_at IS NULL
		)
	`, conversationID, userID).Scan(&activeMember); err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	if !activeMember {
		return conversations.Conversation{}, conversations.ErrForbidden
	}

	conversation.Participants, err = listActiveParticipants(ctx, tx, conversationID)
	if err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	if err := tx.Commit(ctx); err != nil {
		return conversations.Conversation{}, databaseConversationError(err)
	}
	return conversation, nil
}

func (r *ConversationRepository) GetDirectKeyDirectory(
	ctx context.Context,
	userID, conversationID string,
) (conversations.KeyDirectory, error) {
	tx, err := r.pool.BeginTx(ctx, pgx.TxOptions{
		IsoLevel:   pgx.RepeatableRead,
		AccessMode: pgx.ReadOnly,
	})
	if err != nil {
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	defer rollbackMessageTransaction(ctx, tx)

	var conversationType string
	err = tx.QueryRow(ctx, `
		SELECT type
		FROM conversations
		WHERE id = $1
	`, conversationID).Scan(&conversationType)
	if errors.Is(err, pgx.ErrNoRows) {
		return conversations.KeyDirectory{}, conversations.ErrNotFound
	}
	if err != nil {
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	if conversationType != conversations.TypeDirect {
		return conversations.KeyDirectory{}, conversations.ErrUnsupportedKeyDirectory
	}

	var activeMember bool
	if err := tx.QueryRow(ctx, `
		SELECT EXISTS (
			SELECT 1
			FROM conversation_members
			WHERE conversation_id = $1 AND user_id = $2 AND left_at IS NULL
		)
	`, conversationID, userID).Scan(&activeMember); err != nil {
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	if !activeMember {
		return conversations.KeyDirectory{}, conversations.ErrForbidden
	}

	rows, err := tx.Query(ctx, `
		SELECT member.user_id::text
		FROM conversation_members AS member
		JOIN users AS recipient ON recipient.id = member.user_id
		WHERE member.conversation_id = $1
		  AND member.user_id <> $2
		  AND member.left_at IS NULL
		  AND recipient.disabled_at IS NULL
		ORDER BY member.user_id
	`, conversationID, userID)
	if err != nil {
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	var recipientUserIDs []string
	for rows.Next() {
		var recipientUserID string
		if err := rows.Scan(&recipientUserID); err != nil {
			rows.Close()
			return conversations.KeyDirectory{}, databaseConversationError(err)
		}
		recipientUserIDs = append(recipientUserIDs, recipientUserID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	rows.Close()
	if len(recipientUserIDs) != 1 {
		return conversations.KeyDirectory{}, conversations.ErrKeyDirectoryUnavailable
	}

	deviceRows, err := tx.Query(ctx, `
		SELECT id::text, identity_key_public, encryption_key_public
		FROM devices
		WHERE user_id = $1 AND revoked_at IS NULL
		ORDER BY id
	`, recipientUserIDs[0])
	if err != nil {
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	type recipientDevice struct {
		id            string
		identityKey   []byte
		encryptionKey []byte
	}
	var recipientDevices []recipientDevice
	for deviceRows.Next() {
		var device recipientDevice
		if err := deviceRows.Scan(&device.id, &device.identityKey, &device.encryptionKey); err != nil {
			deviceRows.Close()
			return conversations.KeyDirectory{}, databaseConversationError(err)
		}
		recipientDevices = append(recipientDevices, device)
	}
	if err := deviceRows.Err(); err != nil {
		deviceRows.Close()
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	deviceRows.Close()

	if len(recipientDevices) > 1 {
		return conversations.KeyDirectory{}, conversations.ErrMultipleRecipientDevices
	}
	if len(recipientDevices) != 1 ||
		len(recipientDevices[0].identityKey) != ed25519.PublicKeySize ||
		len(recipientDevices[0].encryptionKey) == 0 {
		return conversations.KeyDirectory{}, conversations.ErrKeyDirectoryUnavailable
	}
	if _, err := ecdh.P256().NewPublicKey(recipientDevices[0].encryptionKey); err != nil {
		return conversations.KeyDirectory{}, conversations.ErrKeyDirectoryUnavailable
	}
	device := recipientDevices[0]
	directory := conversations.KeyDirectory{
		ConversationID: conversationID,
		Recipient: conversations.KeyDirectoryDevice{
			UserID:                recipientUserIDs[0],
			DeviceID:              device.id,
			IdentityKeyPublic:     conversations.EncodePublicKey(device.identityKey),
			EncryptionKeyPublic:   conversations.EncodePublicKey(device.encryptionKey),
			IdentityFingerprint:   conversations.Fingerprint(device.identityKey),
			EncryptionFingerprint: conversations.Fingerprint(device.encryptionKey),
		},
	}
	if err := tx.Commit(ctx); err != nil {
		return conversations.KeyDirectory{}, databaseConversationError(err)
	}
	return directory, nil
}

func listActiveParticipants(
	ctx context.Context,
	queryer interface {
		Query(context.Context, string, ...any) (pgx.Rows, error)
	},
	conversationID string,
) ([]conversations.Participant, error) {
	rows, err := queryer.Query(ctx, `
		SELECT user_id::text, role
		FROM conversation_members
		WHERE conversation_id = $1 AND left_at IS NULL
		ORDER BY user_id
	`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	participants := make([]conversations.Participant, 0)
	for rows.Next() {
		var participant conversations.Participant
		if err := rows.Scan(&participant.UserID, &participant.Role); err != nil {
			return nil, err
		}
		participants = append(participants, participant)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return participants, nil
}

func scanConversation(row pgx.Row) (conversations.Conversation, error) {
	var conversation conversations.Conversation
	err := row.Scan(
		&conversation.ID,
		&conversation.Type,
		&conversation.CreatedBy,
		&conversation.CreatedAt,
		&conversation.GroupEpoch,
		&conversation.LastMessageSeq,
	)
	if err != nil {
		return conversations.Conversation{}, err
	}
	conversation.Participants = make([]conversations.Participant, 0)
	return conversation, nil
}

func databaseConversationError(err error) error {
	return fmt.Errorf("%w: %v", conversations.ErrUnavailable, err)
}
