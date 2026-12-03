package apperr

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestRootFamilyCodes pins how a Root Family quiz failure reads: the code
// survives wrapping, the detail keeps its cause, and the learner's message is
// the summary, the code's hint (when it has one) and the code.
func TestRootFamilyCodes(t *testing.T) {
	cause := errors.New("connection reset")
	err := fmt.Errorf("save: %w", Errorf(RootFamilySaveFailed, "insert root family logs for user %d: %w", 7, cause))
	assert.Equal(t, RootFamilySaveFailed, CodeOf(err), "the code survives wrapping")
	assert.ErrorIs(t, err, cause, "the detail keeps the wrapped cause")
	assert.EqualError(t, err, "save: insert root family logs for user 7: connection reset")

	tests := []struct {
		name    string
		summary string
		code    Code
		want    string
	}{
		{name: "no hint", summary: "Couldn't save this round.", code: RootFamilySaveFailed, want: "Couldn't save this round. (Error RFQ-101)"},
		{name: "with hint", summary: "Couldn't save this round.", code: RootFamilyNotFound,
			want: "Couldn't save this round. The notebook changed since this round started — start the quiz again. (Error RFQ-103)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Message(tt.summary, tt.code))
		})
	}
}
