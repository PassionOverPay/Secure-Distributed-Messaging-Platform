package redis

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
)

func newTestClient(t *testing.T) (*Client, *miniredis.Miniredis) {
	t.Helper()

	server, err := miniredis.Run()
	if err != nil {
		t.Fatal("start miniredis test server")
	}
	t.Cleanup(server.Close)

	client, err := New("redis://" + server.Addr())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = client.Close()
	})
	return client, server
}

func TestChallengeStorageUsesTTLAndCompareAndDelete(t *testing.T) {
	client, server := newTestClient(t)
	ctx := context.Background()

	if err := client.SetWithTTL(ctx, "challenge", "first", time.Minute); err != nil {
		t.Fatal(err)
	}
	value, found, err := client.GetValue(ctx, "challenge")
	if err != nil || !found || value != "first" {
		t.Fatalf("GetValue() = (%q, %t, %v), want first challenge", value, found, err)
	}

	deleted, err := client.CompareAndDelete(ctx, "challenge", "stale")
	if err != nil || deleted {
		t.Fatalf("CompareAndDelete(stale) = (%t, %v), want false", deleted, err)
	}
	value, found, err = client.GetValue(ctx, "challenge")
	if err != nil || !found || value != "first" {
		t.Fatalf("stale compare deleted current challenge: (%q, %t, %v)", value, found, err)
	}

	if err := client.SetWithTTL(ctx, "challenge", "newer", time.Minute); err != nil {
		t.Fatal(err)
	}
	deleted, err = client.CompareAndDelete(ctx, "challenge", "first")
	if err != nil || deleted {
		t.Fatalf("CompareAndDelete(replaced) = (%t, %v), want false", deleted, err)
	}
	value, found, err = client.GetValue(ctx, "challenge")
	if err != nil || !found || value != "newer" {
		t.Fatalf("stale cleanup removed newer challenge: (%q, %t, %v)", value, found, err)
	}

	server.FastForward(time.Minute)
	_, found, err = client.GetValue(ctx, "challenge")
	if err != nil || found {
		t.Fatalf("expired GetValue() found=%t err=%v, want missing", found, err)
	}
}

func TestCompareAndDeleteConsumesChallengeOnlyOnceConcurrently(t *testing.T) {
	client, _ := newTestClient(t)
	ctx := context.Background()
	const workers = 32

	if err := client.SetWithTTL(ctx, "challenge", "record", time.Minute); err != nil {
		t.Fatal(err)
	}

	var successfulDeletes atomic.Int32
	var wait sync.WaitGroup
	errorsFound := make(chan error, workers)
	for range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			deleted, err := client.CompareAndDelete(ctx, "challenge", "record")
			if err != nil {
				errorsFound <- err
				return
			}
			if deleted {
				successfulDeletes.Add(1)
			}
		}()
	}
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Fatal(err)
	}

	if got := successfulDeletes.Load(); got != 1 {
		t.Fatalf("successful deletes = %d, want 1", got)
	}
}

func TestTakeValueConsumesTicketOnlyOnceConcurrently(t *testing.T) {
	client, _ := newTestClient(t)
	ctx := context.Background()
	const workers = 32

	if err := client.SetWithTTL(ctx, "ticket", "identity", time.Minute); err != nil {
		t.Fatal(err)
	}
	var consumed atomic.Int32
	var wait sync.WaitGroup
	errorsFound := make(chan error, workers)
	for range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			value, found, err := client.TakeValue(ctx, "ticket")
			if err != nil {
				errorsFound <- err
				return
			}
			if found {
				if value != "identity" {
					errorsFound <- errors.New("unexpected ticket value")
					return
				}
				consumed.Add(1)
			}
		}()
	}
	wait.Wait()
	close(errorsFound)
	for err := range errorsFound {
		t.Fatal(err)
	}
	if got := consumed.Load(); got != 1 {
		t.Fatalf("successful ticket consumes = %d, want 1", got)
	}
}

func TestIncrementWithTTLIsAtomic(t *testing.T) {
	client, _ := newTestClient(t)
	ctx := context.Background()
	const workers = 32

	var wait sync.WaitGroup
	values := make(chan int64, workers)
	errorsFound := make(chan error, workers)
	for range workers {
		wait.Add(1)
		go func() {
			defer wait.Done()
			value, err := client.IncrementWithTTL(ctx, "counter", time.Minute)
			if err != nil {
				errorsFound <- err
				return
			}
			values <- value
		}()
	}
	wait.Wait()
	close(values)
	close(errorsFound)
	for err := range errorsFound {
		t.Fatal(err)
	}

	seen := make(map[int64]bool, workers)
	for value := range values {
		if seen[value] {
			t.Fatalf("duplicate atomic counter value %d", value)
		}
		seen[value] = true
	}
	if len(seen) != workers {
		t.Fatalf("unique counter values = %d, want %d", len(seen), workers)
	}
}

func TestRedisOperationErrorsAreSanitized(t *testing.T) {
	client, server := newTestClient(t)
	server.Close()

	if _, _, err := client.GetValue(context.Background(), "key"); err == nil {
		t.Fatal("GetValue() error = nil, want Redis connection error")
	}
	if err := client.SetWithTTL(context.Background(), "key", "value", time.Minute); err == nil {
		t.Fatal("SetWithTTL() error = nil, want Redis connection error")
	}
	if _, err := client.CompareAndDelete(context.Background(), "key", "value"); err == nil {
		t.Fatal("CompareAndDelete() error = nil, want Redis connection error")
	}
	if _, _, err := client.TakeValue(context.Background(), "key"); err == nil {
		t.Fatal("TakeValue() error = nil, want Redis connection error")
	}
	if _, err := client.IncrementWithTTL(context.Background(), "key", time.Minute); err == nil {
		t.Fatal("IncrementWithTTL() error = nil, want Redis connection error")
	}
}
