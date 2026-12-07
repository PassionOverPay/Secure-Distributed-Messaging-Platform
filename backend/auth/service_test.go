package auth

import (
	"bytes"
	"context"
	"crypto/elliptic"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/devices"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/infrastructure/redis"
	"github.com/PassionOverPay/Secure-Distributed-Messaging-Platform/backend/users"
	"github.com/alicebob/miniredis/v2"
)

type capturedOTP struct {
	email string
	code  string
}

type mockEmailSender struct {
	mu       sync.Mutex
	messages []capturedOTP
	err      error
	after    func(context.Context, string, string)
}

func (s *mockEmailSender) SendOTP(ctx context.Context, email, code string) error {
	s.mu.Lock()
	s.messages = append(s.messages, capturedOTP{email: email, code: code})
	after := s.after
	err := s.err
	s.mu.Unlock()
	if after != nil {
		after(ctx, email, code)
	}
	return err
}

func (s *mockEmailSender) latest() capturedOTP {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.messages[len(s.messages)-1]
}

func (s *mockEmailSender) count() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.messages)
}

type fakeUserRepository struct {
	mu      sync.Mutex
	users   map[string]users.User
	created int
	err     error
}

type fakeDeviceRepository struct {
	mu         sync.Mutex
	registered map[string]devices.Device
	calls      int
	err        error
}

func newFakeDeviceRepository() *fakeDeviceRepository {
	return &fakeDeviceRepository{registered: make(map[string]devices.Device)}
}

func (r *fakeDeviceRepository) Register(
	_ context.Context,
	userID string,
	registration devices.Registration,
) (devices.Device, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.calls++
	if r.err != nil {
		return devices.Device{}, r.err
	}

	key := fmt.Sprintf("%s:%d", userID, registration.RegistrationID)
	if existing, ok := r.registered[key]; ok {
		if existing.Name != registration.Name ||
			!bytes.Equal(existing.IdentityKeyPublic, registration.IdentityKeyPublic) ||
			!bytes.Equal(existing.EncryptionKeyPublic, registration.EncryptionKeyPublic) {
			return devices.Device{}, devices.ErrRegistrationConflict
		}
		return existing, nil
	}
	device := devices.Device{
		ID:                  fmt.Sprintf("test-device-%d", registration.RegistrationID),
		UserID:              userID,
		Name:                registration.Name,
		IdentityKeyPublic:   append([]byte(nil), registration.IdentityKeyPublic...),
		EncryptionKeyPublic: append([]byte(nil), registration.EncryptionKeyPublic...),
		RegistrationID:      registration.RegistrationID,
	}
	r.registered[key] = device
	return device, nil
}

func (r *fakeDeviceRepository) callCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.calls
}

func (r *fakeDeviceRepository) deviceCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.registered)
}

func newFakeUserRepository() *fakeUserRepository {
	return &fakeUserRepository{users: make(map[string]users.User)}
}

func (r *fakeUserRepository) FindOrCreateByEmail(_ context.Context, email string) (users.User, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return users.User{}, r.err
	}
	if user, ok := r.users[email]; ok {
		return user, nil
	}
	user := users.User{ID: "test-user-id", Email: email, CreatedAt: time.Now()}
	r.users[email] = user
	r.created++
	return user, nil
}

func (r *fakeUserRepository) creationCount() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.created
}

func newServiceFixture(t *testing.T, sender EmailSender, repository users.Repository) (*Service, *redis.Client, *miniredis.Miniredis) {
	t.Helper()

	server, err := miniredis.Run()
	if err != nil {
		t.Fatal("start miniredis test server")
	}
	t.Cleanup(server.Close)

	store, err := redis.New("redis://" + server.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = store.Close()
	})

	service, err := NewService([]byte("0123456789abcdef0123456789abcdef"), store, repository, sender)
	if err != nil {
		t.Fatal(err)
	}
	return service, store, server
}

func newDeviceEnrollmentFixture(
	t *testing.T,
) (*Service, *mockEmailSender, *fakeDeviceRepository, *miniredis.Miniredis) {
	t.Helper()
	sender := &mockEmailSender{}
	service, _, server := newServiceFixture(t, sender, newFakeUserRepository())
	repository := newFakeDeviceRepository()
	service.devices = repository
	service.sessions = newFakeSessionRepository()
	return service, sender, repository, server
}

func requestEnrollmentToken(t *testing.T, service *Service, sender *mockEmailSender, email, clientIP string) string {
	t.Helper()
	if err := service.RequestOTP(context.Background(), email, clientIP); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	_, token, err := service.VerifyOTPAndIssueEnrollmentToken(
		context.Background(),
		email,
		sender.latest().code,
		clientIP,
	)
	if err != nil {
		t.Fatal("VerifyOTPAndIssueEnrollmentToken() failed")
	}
	return token
}

func validDeviceRegistration(name string, registrationID int32) devices.Registration {
	curve := elliptic.P256()
	return devices.Registration{
		Name:                name,
		IdentityKeyPublic:   bytes.Repeat([]byte{byte(registrationID)}, 32),
		EncryptionKeyPublic: elliptic.Marshal(curve, curve.Params().Gx, curve.Params().Gy),
		RegistrationID:      registrationID,
	}
}

func TestRequestAndVerifyOTPCreatesUser(t *testing.T) {
	sender := &mockEmailSender{}
	repository := newFakeUserRepository()
	service, store, _ := newServiceFixture(t, sender, repository)
	ctx := context.Background()

	if err := service.RequestOTP(ctx, " Alice@Example.COM ", "192.0.2.10"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	sent := sender.latest()
	if sent.email != "alice@example.com" || !isOTPCode(sent.code) {
		t.Fatal("email sender received an unexpected OTP message")
	}

	record, found, err := store.GetValue(ctx, service.challengeKey(sent.email))
	if err != nil || !found || record == sent.code {
		t.Fatal("Redis did not contain an opaque OTP verification record")
	}

	user, err := service.VerifyOTP(ctx, "ALICE@example.com", sent.code, "192.0.2.10")
	if err != nil {
		t.Fatal("VerifyOTP() failed for a valid code")
	}
	if user.ID != "test-user-id" || user.Email != "alice@example.com" {
		t.Fatal("verification returned an unexpected user")
	}
	if repository.creationCount() != 1 {
		t.Fatalf("created users = %d, want 1", repository.creationCount())
	}
}

func TestVerifyOTPReturnsExistingUserWithoutCreatingAnother(t *testing.T) {
	sender := &mockEmailSender{}
	repository := newFakeUserRepository()
	repository.users["alice@example.com"] = users.User{
		ID:    "existing-user-id",
		Email: "alice@example.com",
	}
	service, _, _ := newServiceFixture(t, sender, repository)
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.11"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	user, err := service.VerifyOTP(ctx, "alice@example.com", sender.latest().code, "192.0.2.11")
	if err != nil {
		t.Fatal("VerifyOTP() failed for an existing user")
	}
	if user.ID != "existing-user-id" || repository.creationCount() != 0 {
		t.Fatal("existing user was not returned unchanged")
	}
}

func TestVerifyOTPRejectsDisabledUser(t *testing.T) {
	sender := &mockEmailSender{}
	repository := newFakeUserRepository()
	disabledAt := time.Now()
	repository.users["alice@example.com"] = users.User{
		ID:         "disabled-user-id",
		Email:      "alice@example.com",
		DisabledAt: &disabledAt,
	}
	service, _, _ := newServiceFixture(t, sender, repository)
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.12"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	_, err := service.VerifyOTP(ctx, "alice@example.com", sender.latest().code, "192.0.2.12")
	if !errors.Is(err, ErrAccountDisabled) {
		t.Fatal("VerifyOTP() did not reject a disabled user")
	}
	if repository.creationCount() != 0 {
		t.Fatal("disabled user was reactivated or recreated")
	}
}

func TestRequestOTPReplacesOlderChallenge(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.13"); err != nil {
		t.Fatal("first RequestOTP() failed")
	}
	first := sender.latest().code
	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.13"); err != nil {
		t.Fatal("second RequestOTP() failed")
	}
	second := sender.latest().code

	if _, err := service.VerifyOTP(ctx, "alice@example.com", first, "192.0.2.13"); !errors.Is(err, ErrInvalidOTP) {
		t.Fatal("older OTP remained valid after a new OTP was issued")
	}
	if _, err := service.VerifyOTP(ctx, "alice@example.com", second, "192.0.2.13"); err != nil {
		t.Fatal("new OTP was not valid")
	}
}

func TestExpiredOTPIsRejected(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, server := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.14"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	server.FastForward(otpValidity)

	if _, err := service.VerifyOTP(ctx, "alice@example.com", sender.latest().code, "192.0.2.14"); !errors.Is(err, ErrInvalidOTP) {
		t.Fatal("expired OTP was accepted")
	}
}

func TestInvalidOTPDoesNotConsumeChallengeUntilLimit(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.15"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	wrongCode := "000000"
	if sender.latest().code == wrongCode {
		wrongCode = "000001"
	}
	if _, err := service.VerifyOTP(ctx, "alice@example.com", wrongCode, "192.0.2.15"); !errors.Is(err, ErrInvalidOTP) {
		t.Fatal("invalid OTP returned unexpected error")
	}
	if _, err := service.VerifyOTP(ctx, "alice@example.com", sender.latest().code, "192.0.2.15"); err != nil {
		t.Fatal("valid OTP was consumed by an earlier invalid attempt")
	}
}

func TestOTPReuseIsRejected(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.16"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	code := sender.latest().code
	if _, err := service.VerifyOTP(ctx, "alice@example.com", code, "192.0.2.16"); err != nil {
		t.Fatal("first verification failed")
	}
	if _, err := service.VerifyOTP(ctx, "alice@example.com", code, "192.0.2.16"); !errors.Is(err, ErrInvalidOTP) {
		t.Fatal("consumed OTP was reusable")
	}
}

func TestVerifyOTPRejectsConcurrentReuse(t *testing.T) {
	sender := &mockEmailSender{}
	repository := newFakeUserRepository()
	service, _, _ := newServiceFixture(t, sender, repository)
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.17"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	code := sender.latest().code

	const attempts = 16
	var wait sync.WaitGroup
	var successfulVerifications atomic.Int32
	for range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := service.VerifyOTP(ctx, "alice@example.com", code, "192.0.2.17"); err == nil {
				successfulVerifications.Add(1)
			}
		}()
	}
	wait.Wait()
	successCount := successfulVerifications.Load()
	if successCount != 1 {
		t.Fatalf("successful verifications = %d, want 1", successCount)
	}
	if repository.creationCount() != 1 {
		t.Fatal("concurrent verification created multiple users")
	}
}

func TestRequestRateLimit(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()

	for range requestEmailLimit {
		if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.18"); err != nil {
			t.Fatal("request within limit failed")
		}
	}
	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.18"); !errors.Is(err, ErrRateLimited) {
		t.Fatal("request over limit was not rejected")
	}
	if sender.count() != requestEmailLimit {
		t.Fatalf("emails sent = %d, want %d", sender.count(), requestEmailLimit)
	}
}

func TestRequestIPRateLimit(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()

	for attempt := 0; attempt < requestIPLimit; attempt++ {
		email := fmt.Sprintf("user%d@example.com", attempt)
		if err := service.RequestOTP(ctx, email, "192.0.2.23"); err != nil {
			t.Fatal("request within IP limit failed")
		}
	}
	if err := service.RequestOTP(ctx, "another@example.com", "192.0.2.23"); !errors.Is(err, ErrRateLimited) {
		t.Fatal("request over IP limit was not rejected")
	}
	if sender.count() != requestIPLimit {
		t.Fatalf("emails sent = %d, want %d", sender.count(), requestIPLimit)
	}
}

func TestChallengeVerificationRateLimitInvalidatesChallenge(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, _ := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()
	const email = "alice@example.com"
	const clientIP = "192.0.2.24"

	if err := service.RequestOTP(ctx, email, clientIP); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	code := sender.latest().code
	wrongCode := "000000"
	if code == wrongCode {
		wrongCode = "000001"
	}
	for attempt := 0; attempt < verifyChallengeLimit; attempt++ {
		_, err := service.VerifyOTP(ctx, email, wrongCode, clientIP)
		if attempt == verifyChallengeLimit-1 {
			if !errors.Is(err, ErrRateLimited) {
				t.Fatal("maximum invalid attempts were not rate limited")
			}
		} else if !errors.Is(err, ErrInvalidOTP) {
			t.Fatal("invalid OTP returned unexpected error before limit")
		}
	}
	if _, err := service.VerifyOTP(ctx, email, code, clientIP); !errors.Is(err, ErrInvalidOTP) {
		t.Fatal("challenge remained valid after reaching the verification limit")
	}
}

func TestEmailDeliveryFailureDeletesOnlyItsOwnChallenge(t *testing.T) {
	sender := &mockEmailSender{err: errors.New("provider failure")}
	service, store, _ := newServiceFixture(t, sender, newFakeUserRepository())
	ctx := context.Background()
	const email = "alice@example.com"
	const newerRecord = "v1:0123456789abcdef0123456789abcdef:abcdef"
	sender.after = func(ctx context.Context, email, _ string) {
		if err := store.SetWithTTL(ctx, service.challengeKey(email), newerRecord, time.Minute); err != nil {
			t.Error("store newer challenge")
		}
	}

	if err := service.RequestOTP(ctx, email, "192.0.2.19"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("email delivery failure was not reported")
	}
	record, found, err := store.GetValue(ctx, service.challengeKey(email))
	if err != nil || !found || record != newerRecord {
		t.Fatal("failed delivery cleanup deleted a newer challenge")
	}
}

func TestPostgreSQLErrorDoesNotReuseConsumedOTP(t *testing.T) {
	sender := &mockEmailSender{}
	repository := &fakeUserRepository{users: make(map[string]users.User), err: errors.New("database failure")}
	service, store, _ := newServiceFixture(t, sender, repository)
	ctx := context.Background()

	if err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.20"); err != nil {
		t.Fatal("RequestOTP() failed")
	}
	_, err := service.VerifyOTP(ctx, "alice@example.com", sender.latest().code, "192.0.2.20")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatal("database failure was not mapped to an unavailable error")
	}
	if _, found, getErr := store.GetValue(ctx, service.challengeKey("alice@example.com")); getErr != nil || found {
		t.Fatal("OTP remained available after a persistence failure")
	}
}

func TestRedisErrorsFailClosed(t *testing.T) {
	sender := &mockEmailSender{}
	service, _, server := newServiceFixture(t, sender, newFakeUserRepository())
	server.Close()

	if err := service.RequestOTP(context.Background(), "alice@example.com", "192.0.2.21"); !errors.Is(err, ErrUnavailable) {
		t.Fatal("Redis request error was not mapped to unavailable")
	}
	if sender.count() != 0 {
		t.Fatal("email was sent without storing a challenge")
	}
}

func TestUnconfiguredEmailSenderFailsClosed(t *testing.T) {
	service, store, _ := newServiceFixture(t, UnconfiguredEmailSender{}, newFakeUserRepository())

	ctx := context.Background()
	err := service.RequestOTP(ctx, "alice@example.com", "192.0.2.22")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatal("unconfigured email sender did not fail closed")
	}
	if _, found, getErr := store.GetValue(ctx, service.challengeKey("alice@example.com")); getErr != nil || found {
		t.Fatal("unconfigured email sender left a challenge in Redis")
	}
}

func TestEnrollmentTokenExpires(t *testing.T) {
	service, sender, repository, server := newDeviceEnrollmentFixture(t)
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.40")
	server.FastForward(enrollmentValidity)

	_, err := service.EnrollDevice(context.Background(), token, validDeviceRegistration("phone", 1))
	if !errors.Is(err, ErrInvalidEnrollmentToken) {
		t.Fatalf("EnrollDevice() error = %v, want expired enrollment token", err)
	}
	if repository.callCount() != 0 {
		t.Fatal("expired enrollment token reached the device repository")
	}
}

func TestEnrollmentTokenIsSingleUse(t *testing.T) {
	service, sender, repository, _ := newDeviceEnrollmentFixture(t)
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.41")
	registration := validDeviceRegistration("phone", 2)

	if _, err := service.EnrollDevice(context.Background(), token, registration); err != nil {
		t.Fatalf("first EnrollDevice() failed: %v", err)
	}
	if _, err := service.EnrollDevice(context.Background(), token, registration); !errors.Is(err, ErrInvalidEnrollmentToken) {
		t.Fatalf("second EnrollDevice() error = %v, want consumed-token error", err)
	}
	if repository.callCount() != 1 {
		t.Fatalf("device repository calls = %d, want 1", repository.callCount())
	}
}

func TestConcurrentEnrollmentTokenConsumptionRegistersOnce(t *testing.T) {
	service, sender, repository, _ := newDeviceEnrollmentFixture(t)
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.42")
	registration := validDeviceRegistration("phone", 3)

	const attempts = 16
	var wait sync.WaitGroup
	var successfulEnrollments atomic.Int32
	for range attempts {
		wait.Add(1)
		go func() {
			defer wait.Done()
			if _, err := service.EnrollDevice(context.Background(), token, registration); err == nil {
				successfulEnrollments.Add(1)
			}
		}()
	}
	wait.Wait()

	if count := successfulEnrollments.Load(); count != 1 {
		t.Fatalf("successful enrollments = %d, want 1", count)
	}
	if repository.callCount() != 1 {
		t.Fatalf("device repository calls = %d, want 1", repository.callCount())
	}
}

func TestInvalidDeviceRegistrationDoesNotConsumeEnrollmentToken(t *testing.T) {
	service, sender, repository, _ := newDeviceEnrollmentFixture(t)
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.43")
	invalid := validDeviceRegistration("phone", 4)
	invalid.IdentityKeyPublic = invalid.IdentityKeyPublic[:31]

	if _, err := service.EnrollDevice(context.Background(), token, invalid); !errors.Is(err, ErrInvalidDeviceRegistration) {
		t.Fatalf("EnrollDevice() error = %v, want invalid registration", err)
	}
	if repository.callCount() != 0 {
		t.Fatal("invalid registration reached the device repository")
	}
	if _, err := service.EnrollDevice(context.Background(), token, validDeviceRegistration("phone", 4)); err != nil {
		t.Fatalf("valid retry after input correction failed: %v", err)
	}
}

func TestDuplicateDeviceRegistrationIsRejected(t *testing.T) {
	service, sender, _, _ := newDeviceEnrollmentFixture(t)
	registration := validDeviceRegistration("phone", 5)

	firstToken := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.44")
	if _, err := service.EnrollDevice(context.Background(), firstToken, registration); err != nil {
		t.Fatalf("first device registration failed: %v", err)
	}

	secondToken := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.45")
	conflicting := validDeviceRegistration("tablet", 5)
	if _, err := service.EnrollDevice(context.Background(), secondToken, conflicting); !errors.Is(err, ErrDeviceRegistrationConflict) {
		t.Fatalf("duplicate registration error = %v, want device registration conflict", err)
	}
}

func TestIdenticalDeviceRegistrationRetryIsIdempotent(t *testing.T) {
	service, sender, repository, _ := newDeviceEnrollmentFixture(t)
	registration := validDeviceRegistration("phone", 8)

	firstToken := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.49")
	first, err := service.EnrollDevice(context.Background(), firstToken, registration)
	if err != nil {
		t.Fatalf("first device registration failed: %v", err)
	}

	retryToken := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.50")
	retried, err := service.EnrollDevice(context.Background(), retryToken, registration)
	if err != nil {
		t.Fatalf("identical device registration retry failed: %v", err)
	}
	if retried.ID != first.ID || repository.deviceCount() != 1 {
		t.Fatal("identical retry created a duplicate device")
	}
}

func TestEnrollmentRedisErrorFailsClosed(t *testing.T) {
	service, sender, repository, server := newDeviceEnrollmentFixture(t)
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.46")
	server.Close()

	if _, err := service.EnrollDevice(context.Background(), token, validDeviceRegistration("phone", 6)); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("EnrollDevice() error = %v, want unavailable", err)
	}
	if repository.callCount() != 0 {
		t.Fatal("device registration proceeded after a Redis error")
	}
}

func TestEnrollmentPostgreSQLErrorIsSanitized(t *testing.T) {
	service, sender, repository, _ := newDeviceEnrollmentFixture(t)
	repository.err = errors.New("database details must not escape")
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.47")

	_, err := service.EnrollDevice(context.Background(), token, validDeviceRegistration("phone", 7))
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("EnrollDevice() error = %v, want unavailable", err)
	}
	if strings.Contains(err.Error(), "database details") {
		t.Fatal("database error escaped the service")
	}
}

func TestEnrollmentTokenRedisValueContainsOnlyBoundUserID(t *testing.T) {
	service, sender, _, _ := newDeviceEnrollmentFixture(t)
	token := requestEnrollmentToken(t, service, sender, "alice@example.com", "192.0.2.48")
	key, valid := service.enrollmentKey(token)
	if !valid || strings.Contains(key, token) {
		t.Fatal("enrollment token was not stored under a one-way digest")
	}
	value, found, err := service.store.GetValue(context.Background(), key)
	if err != nil || !found || value != "test-user-id" {
		t.Fatal("Redis did not store only the user binding for the enrollment token")
	}
}
