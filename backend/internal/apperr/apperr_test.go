package apperr

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestErrorf(t *testing.T) {
	cause := errors.New("connection reset")
	err := fmt.Errorf("resolve: %w", Errorf(SaveNoteLookupFailed, "could not look up note %d: %w", 7, cause))

	assert.Equal(t, SaveNoteLookupFailed, CodeOf(err), "the code survives wrapping")
	assert.ErrorIs(t, err, cause, "the detail keeps the wrapped cause")
	assert.EqualError(t, err, "resolve: could not look up note 7: connection reset")
}

func TestCodeOf_NoCode(t *testing.T) {
	assert.Equal(t, Unknown, CodeOf(errors.New("plain")))
	assert.Equal(t, Unknown, CodeOf(nil))
}

func TestMessage(t *testing.T) {
	tests := []struct {
		name    string
		summary string
		code    Code
		want    string
	}{
		{name: "no hint", summary: "This answer wasn't saved.", code: SaveNotAQuizCard, want: "This answer wasn't saved. (Error SAV-208)"},
		{name: "with hint", summary: "This answer wasn't saved.", code: SaveSessionGone,
			want: "This answer wasn't saved. This quiz session has expired — start the quiz again. (Error SAV-201)"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.Equal(t, tt.want, Message(tt.summary, tt.code))
		})
	}
}
