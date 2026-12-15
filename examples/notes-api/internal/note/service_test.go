package note_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/tinwritescode/C3/examples/notes-api/internal/note"
)

// TestServiceLifecycle demonstrates testing pure business logic with zero HTTP setup.
func TestServiceLifecycle(t *testing.T) {
	svc := note.NewService(note.NewMemoryRepository())
	ctx := context.Background()

	if _, err := svc.Create(ctx, note.CreateInput{Title: "   "}); !errors.Is(err, note.ErrInvalidTitle) {
		t.Fatalf("expected ErrInvalidTitle for blank title, got %v", err)
	}

	if _, err := svc.Create(ctx, note.CreateInput{Title: strings.Repeat("a", 121)}); !errors.Is(err, note.ErrInvalidTitle) {
		t.Fatalf("expected ErrInvalidTitle for overly long title, got %v", err)
	}

	created, err := svc.Create(ctx, note.CreateInput{
		Title: "  Learn Go SoC  ",
		Body:  "Keep handlers thin and domain pure.",
	})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if created.Title != "Learn Go SoC" {
		t.Fatalf("Title = %q, want trimmed title", created.Title)
	}

	got, err := svc.Get(ctx, created.ID)
	if err != nil || got.ID != created.ID {
		t.Fatalf("Get failed: note=%+v err=%v", got, err)
	}

	if err := svc.Delete(ctx, created.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := svc.Get(ctx, created.ID); !errors.Is(err, note.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
