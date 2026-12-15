package pagination_test

import (
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/tinwritescode/C3/internal/platform/pagination"
)

func TestClampLimit(t *testing.T) {
	assert.Equal(t, pagination.DefaultLimit, pagination.ClampLimit(0))
	assert.Equal(t, pagination.DefaultLimit, pagination.ClampLimit(-5))
	assert.Equal(t, 10, pagination.ClampLimit(10))
	assert.Equal(t, pagination.MaxLimit, pagination.ClampLimit(999))
}

func TestCursorRoundTripAndValidation(t *testing.T) {
	ts := time.Date(2026, 12, 15, 14, 0, 0, 123456000, time.UTC)
	id := uuid.MustParse("550e8400-e29b-41d4-a716-446655440000")

	token := pagination.EncodeCursor(ts, id)
	require.NotEmpty(t, token)

	got, err := pagination.DecodeCursor(token)
	require.NoError(t, err)
	assert.True(t, ts.Equal(got.CreatedAt))
	assert.Equal(t, id, got.ID)

	_, err = pagination.DecodeCursor("!!!not-base64!!!")
	require.ErrorIs(t, err, pagination.ErrInvalidCursor)

	_, err = pagination.DecodeCursor("e30") // "{}" missing fields
	require.ErrorIs(t, err, pagination.ErrInvalidCursor)
}

func TestNewCursorPage(t *testing.T) {
	type row struct {
		ID        uuid.UUID
		CreatedAt time.Time
	}
	base := time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC)
	rows := []row{
		{ID: uuid.New(), CreatedAt: base},
		{ID: uuid.New(), CreatedAt: base.Add(time.Second)},
		{ID: uuid.New(), CreatedAt: base.Add(2 * time.Second)},
	}

	// Simulate LIMIT limit+1 returning 3 items for limit=2 -> has_more=true, trimmed to 2.
	page1 := pagination.NewCursorPage(rows, 2, func(r row) string {
		return pagination.EncodeCursor(r.CreatedAt, r.ID)
	})
	assert.Len(t, page1.Items, 2)
	assert.True(t, page1.HasMore)
	assert.Equal(t, 2, page1.Limit)
	require.NotEmpty(t, page1.NextCursor)

	cur, err := pagination.DecodeCursor(page1.NextCursor)
	require.NoError(t, err)
	assert.Equal(t, rows[1].ID, cur.ID)

	// Final page (<= limit) -> has_more=false, empty next_cursor.
	page2 := pagination.NewCursorPage(rows[2:], 2, func(r row) string {
		return pagination.EncodeCursor(r.CreatedAt, r.ID)
	})
	assert.Len(t, page2.Items, 1)
	assert.False(t, page2.HasMore)
	assert.Empty(t, page2.NextCursor)
}

func TestNewOffsetPage(t *testing.T) {
	page := pagination.NewOffsetPage([]string{"a", "b"}, 1, 2, 5)
	assert.Equal(t, 1, page.Page)
	assert.Equal(t, 2, page.Limit)
	assert.Equal(t, int64(5), page.TotalItems)
	assert.Equal(t, 3, page.TotalPages)
	assert.True(t, page.HasMore)

	last := pagination.NewOffsetPage([]string{"e"}, 3, 2, 5)
	assert.False(t, last.HasMore)

	empty := pagination.NewOffsetPage[string](nil, 0, 0, 0)
	assert.Empty(t, empty.Items)
	assert.NotNil(t, empty.Items)
	assert.Equal(t, 1, empty.Page)
	assert.Equal(t, pagination.DefaultLimit, empty.Limit)
	assert.Equal(t, 0, empty.TotalPages)
	assert.False(t, empty.HasMore)
}
