package learning

import (
	"context"
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// stubUpdateLogRepo answers UpdateLog with a fixed result and records calls.
type stubUpdateLogRepo struct {
	LearningRepository
	err   error
	calls int
}

func (r *stubUpdateLogRepo) UpdateLog(context.Context, UpdateLogInput) (UpdateLogResult, error) {
	r.calls++
	if r.err != nil {
		return UpdateLogResult{}, r.err
	}
	return UpdateLogResult{NewNextReviewDate: "2026-07-06"}, nil
}

// TestMultiLearningRepository_UpdateLog pins that a primary that found
// nothing fails the call (the override must not report success) while a
// secondary that lacks the row is tolerated once the primary wrote it.
func TestMultiLearningRepository_UpdateLog(t *testing.T) {
	notFound := fmt.Errorf("find learning log: %w", ErrLogNotFound)
	tests := []struct {
		name               string
		primaryErr         error
		secondaryErr       error
		wantNotFound       bool
		wantSecondaryCalls int
	}{
		{name: "both written", wantSecondaryCalls: 1},
		{name: "primary missing the attempt fails", primaryErr: notFound, wantNotFound: true},
		{name: "secondary missing the attempt is tolerated", secondaryErr: notFound, wantSecondaryCalls: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			primary := &stubUpdateLogRepo{err: tt.primaryErr}
			secondary := &stubUpdateLogRepo{err: tt.secondaryErr}
			res, err := NewMultiLearningRepository(primary, secondary).UpdateLog(context.Background(), UpdateLogInput{})
			assert.Equal(t, tt.wantSecondaryCalls, secondary.calls)
			if tt.wantNotFound {
				require.Error(t, err)
				assert.True(t, errors.Is(err, ErrLogNotFound))
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "2026-07-06", res.NewNextReviewDate)
		})
	}
}
