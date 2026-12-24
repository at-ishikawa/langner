package mock

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/inference"
)

func TestClient_GradeSentences(t *testing.T) {
	tests := []struct {
		name          string
		word          string
		sentence      string
		wantCorrect   bool
		wantCorrected string
		wantNote      bool
	}{
		{"uses the expression", "break the ice", "She told a joke to break the ice.", true, "She told a joke to break the ice.", false},
		{"regular inflection", "break the ice", "He tried breaking the ice with a smile.", true, "He tried breaking the ice with a smile.", false},
		{"e-drop inflection", "make ends meet", "They were barely making ends meet last year.", true, "They were barely making ends meet last year.", false},
		{"filled placeholder", "lose one's temper", "my father loses his temper every morning", true, "My father loses his temper every morning.", true},
		{"meta-sentence", "lose one's temper", "I learned the word lose one's temper today.", false, "I learned the word lose one's temper today.", false},
		{"definition restated", "break the ice", "Break the ice means to start a conversation.", false, "Break the ice means to start a conversation.", false},
		{"too short", "break the ice", "Break the ice.", false, "Break the ice.", false},
		{"word missing", "break the ice", "We had a long talk at the party.", false, "We had a long talk at the party.", false},
		{"wrong-answer sentinel", "break the ice", "wrong break the ice at the party", false, "Wrong break the ice at the party.", true},
		{"empty", "break the ice", "", false, "", false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := NewClient().GradeSentences(context.Background(), []inference.GradeSentenceRequest{
				{Word: "call the shots", Sentence: "The manager calls the shots here."},
				{Word: tt.word, Sentence: tt.sentence},
			})
			require.NoError(t, err)
			require.Len(t, got, 2)
			assert.Equal(t, 0, got[0].Index)
			assert.True(t, got[0].Correct)
			assert.Equal(t, 1, got[1].Index)
			assert.Equal(t, tt.wantCorrect, got[1].Correct, got[1].Reason)
			assert.Equal(t, tt.wantCorrected, got[1].CorrectedSentence)
			assert.Equal(t, tt.wantNote, got[1].GrammarNote != "")
			wantQuality := 1
			if tt.wantCorrect {
				wantQuality = 3
			}
			assert.Equal(t, wantQuality, got[1].Quality)
		})
	}
}

func TestClient_GraderInfo(t *testing.T) {
	assert.Equal(t, inference.GraderInfo{Provider: "mock", Model: "mock"}, inference.DescribeGrader(NewClient()))
}
