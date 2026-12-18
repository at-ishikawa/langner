package quiz

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/at-ishikawa/langner/internal/notebook"
)

// TestExampleData_SentenceSeriesInYAMLHistory drives Word → Sentence over the
// example "sentence-practice" notebook through the real example config with a
// YAML learning history: the Word → Meaning answer is saved by the real write
// path, the sentence attempts land in sentence_logs of the SAME entry (one key
// per word), and the word's learned_logs are untouched.
func TestExampleData_SentenceSeriesInYAMLHistory(t *testing.T) {
	ctx := context.Background()
	learningDir := t.TempDir()
	svc := newExampleServiceWithShuffle(t, learningDir, false)
	ids := []string{"sentence-practice"}

	standard, err := svc.LoadCards(0, ids, true, nil)
	require.NoError(t, err)
	var temper Card
	for _, c := range standard {
		if c.Entry == "lose one's temper" {
			temper = c
		}
	}
	require.Equal(t, "lose-temper-sp", temper.ID)
	require.NoError(t, svc.SaveResult(ctx, 0, temper, GradeResult{Correct: true, Quality: 4}, 1000))

	cards, err := svc.LoadSentenceCards(0, ids, false, nil, false, false)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	assert.Equal(t, "lose one's temper", cards[0].Entry)

	_, err = svc.SaveSentenceResultInfo(ctx, 0, cards[0], GradeResult{Correct: false, Quality: 1, Reason: "You quote the idiom."}, 20000)
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(learningDir, "sentence-practice.yml"))
	require.NoError(t, err)
	var histories []notebook.LearningHistory
	require.NoError(t, yaml.Unmarshal(raw, &histories))
	expr := notebook.FindExpressionInHistories(histories, "lose-temper-sp")
	require.NotNil(t, expr)
	require.Len(t, expr.LearnedLogs, 1, "the Word → Meaning answer only")
	assert.Equal(t, string(notebook.QuizTypeNotebook), expr.LearnedLogs[0].QuizType)
	require.Len(t, expr.SentenceLogs, 1)
	assert.Equal(t, notebook.LearnedStatusMisunderstood, expr.SentenceLogs[0].Status)
	assert.Equal(t, string(notebook.QuizTypeSentence), expr.SentenceLogs[0].QuizType)
	assert.Contains(t, string(raw), "sentence_logs:")

	// The miss keeps it due in Word → Sentence, and Word → Meaning still has it
	// scheduled.
	cards, err = svc.LoadSentenceCards(0, ids, false, nil, false, false)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	standard, err = svc.LoadCards(0, ids, false, nil)
	require.NoError(t, err)
	assert.Empty(t, standard, "nothing else was answered, and lose one's temper is inside its Word → Meaning interval")

	// The Relearn pool re-drills the miss as a Word → Sentence card.
	pool, err := svc.LoadRelearnPool(0, expr.SentenceLogs[0].LearnedAt.AddDate(0, 0, -1))
	require.NoError(t, err)
	require.Len(t, pool, 1)
	assert.Equal(t, notebook.QuizTypeSentence, pool[0].Format)
	assert.Equal(t, "lose one's temper", pool[0].Entry)
	assert.Equal(t, "lose one's temper", pool[0].VocabCard().Entry)
	require.NotEmpty(t, pool[0].Examples)
	assert.Equal(t, "lost his temper", pool[0].Examples[0].Highlight)
}
