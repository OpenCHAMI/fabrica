// SPDX-FileCopyrightText: 2026 OpenCHAMI Contributors
//
// SPDX-License-Identifier: MIT

package revision

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
)

func TestFileStoreStatusWriteETagMatchesSeriesRead(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		write func(context.Context, *FileStore[string], string) (string, error)
	}{
		{
			name: "structured status",
			write: func(ctx context.Context, store *FileStore[string], name string) (string, error) {
				return store.UpdateStatus(ctx, name, map[string]string{"phase": "ready"})
			},
		},
		{
			name: "raw JSON with indentation and unescaped text",
			write: func(ctx context.Context, store *FileStore[string], name string) (string, error) {
				return store.MutateStatus(ctx, name, func(json.RawMessage, string) (json.RawMessage, error) {
					return json.RawMessage(`{ "phase": "<ready>&", "detail": { "progress": 100 } }`), nil
				})
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx := t.Context()
			dir := t.TempDir()
			store, err := NewFileStore[string](dir, "BootConfig")
			if err != nil {
				t.Fatal(err)
			}
			if _, _, err := store.CreateSeries(ctx, "compute", "initial", "digest", "content"); err != nil {
				t.Fatal(err)
			}
			next, _, before, err := store.EnsureRevision(ctx, "compute", "next", "next-digest", "next-content")
			if err != nil {
				t.Fatal(err)
			}
			written, err := tc.write(ctx, store, "compute")
			if err != nil {
				t.Fatal(err)
			}
			reopened, err := NewFileStore[string](dir, "BootConfig")
			if err != nil {
				t.Fatal(err)
			}
			_, current, err := reopened.GetSeries(ctx, "compute")
			if err != nil {
				t.Fatal(err)
			}
			if written == "" || current != written {
				t.Fatalf("status write ETag %q differs from current series ETag %q", written, current)
			}
			if _, err := reopened.PromoteDefault(ctx, "compute", next.Metadata.UID, before); !errors.Is(err, ErrPreconditionFailed) {
				t.Fatalf("promote with pre-status ETag: %v, want a stale precondition", err)
			}
			promoted, err := reopened.PromoteDefault(ctx, "compute", next.Metadata.UID, written)
			if err != nil {
				t.Fatal(err)
			}
			if promoted.Status.DefaultRevisionUID != next.Metadata.UID {
				t.Fatalf("default revision after promotion = %q, want %q", promoted.Status.DefaultRevisionUID, next.Metadata.UID)
			}
		})
	}
}

func TestFileStoreConcurrentStatusPreconditions(t *testing.T) {
	t.Parallel()
	store, err := NewFileStore[string](t.TempDir(), "BootConfig")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	_, etag, err := store.CreateSeries(ctx, "compute", "initial", "digest", "content")
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{}, 2)
	release := make(chan struct{})
	results := make(chan error, 2)
	for _, value := range []string{"Ready", "Pending"} {
		go func(value string) {
			_, err := store.MutateStatus(ctx, "compute", func(_ json.RawMessage, currentETag string) (json.RawMessage, error) {
				if currentETag != etag {
					return nil, &PreconditionError{CurrentETag: currentETag}
				}
				// A reentrant read must not deadlock during validation.
				var status any
				if err := store.GetStatus(ctx, "compute", &status); err != nil {
					return nil, err
				}
				ready <- struct{}{}
				<-release
				return json.Marshal(value)
			})
			results <- err
		}(value)
	}
	for range 2 {
		<-ready
	}
	close(release)
	succeeded, rejected := 0, 0
	for range 2 {
		err := <-results
		switch {
		case err == nil:
			succeeded++
		case errors.Is(err, ErrPreconditionFailed):
			rejected++
		default:
			t.Fatalf("status mutation: %v", err)
		}
	}
	if succeeded != 1 || rejected != 1 {
		t.Fatalf("successes=%d precondition failures=%d", succeeded, rejected)
	}
	records, err := store.ListRevisions(ctx, "compute")
	if err != nil || len(records) != 1 {
		t.Fatalf("status mutation changed revision history: %v, %v", records, err)
	}
}

func TestFileStoreStatusMutationRevalidatesFreshState(t *testing.T) {
	t.Parallel()
	store, err := NewFileStore[string](t.TempDir(), "BootConfig")
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	if _, _, err := store.CreateSeriesWithStatus(ctx, "compute", "initial", "digest", "content", map[string]string{"base": "initial"}); err != nil {
		t.Fatal(err)
	}
	attempts := 0
	_, err = store.MutateStatus(ctx, "compute", func(raw json.RawMessage, _ string) (json.RawMessage, error) {
		attempts++
		var status map[string]string
		if err := json.Unmarshal(raw, &status); err != nil {
			return nil, err
		}
		if attempts == 1 {
			// Simulate a competing write between validation and commit.
			if _, err := store.UpdateStatus(ctx, "compute", map[string]string{"base": "concurrent"}); err != nil {
				return nil, err
			}
		}
		status["phase"] = "Ready"
		return json.Marshal(status)
	})
	if err != nil {
		t.Fatal(err)
	}
	var status map[string]string
	if err := store.GetStatus(ctx, "compute", &status); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || status["base"] != "concurrent" || status["phase"] != "Ready" {
		t.Fatalf("attempts=%d status=%v", attempts, status)
	}
}
