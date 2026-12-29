package quiz

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	mock_inference "github.com/at-ishikawa/langner/internal/mocks/inference"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// createStoryFixtures creates story notebook fixtures in storiesDir with a learning file in learningDir.
func createStoryFixtures(t *testing.T, storiesDir, learningDir string) {
	t.Helper()
	storyDir := filepath.Join(storiesDir, "test-story")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: test-story
name: Test Story
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Chapter One"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "Opening"
      conversations:
        - speaker: "Alice"
          quote: "That sounds preposterous to me."
      definitions:
        - expression: "preposterous"
          meaning: "contrary to reason or common sense"
`), 0644))
	// Write a learning history file so the notebook is recognised
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "test-story.yml"), []byte(`- metadata:
    notebook_id: test-story
    title: "Chapter One"
  scenes:
    - metadata:
        title: "Opening"
      expressions:
        - expression: "preposterous"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0644))
}

// createFlashcardFixtures creates flashcard notebook fixtures in flashcardsDir with a learning file in learningDir.
func createFlashcardFixtures(t *testing.T, flashcardsDir, learningDir string) {
	t.Helper()
	vocabDir := filepath.Join(flashcardsDir, "test-vocab")
	require.NoError(t, os.MkdirAll(vocabDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "index.yml"), []byte(`id: test-vocab
name: Test Vocabulary
notebooks:
  - ./cards.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "cards.yml"), []byte(`- title: "Basic Words"
  date: 2025-01-15T00:00:00Z
  cards:
    - expression: "serendipity"
      meaning: "a fortunate discovery by accident"
      examples:
        - "It was pure serendipity that they met."
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "test-vocab.yml"), []byte(`- metadata:
    notebook_id: test-vocab
    title: "Basic Words"
    type: "flashcard"
  expressions:
    - expression: "serendipity"
      learned_logs:
        - status: "misunderstood"
          learned_at: "2025-01-14"
          quiz_type: "freeform"
`), 0644))
}

func newTestService(t *testing.T, openaiClient inference.Client) *Service {
	t.Helper()
	learningDir := t.TempDir()
	return NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{t.TempDir()},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(openaiClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
}

func newTestServiceWithFixtures(t *testing.T, openaiClient inference.Client) (*Service, string) {
	t.Helper()
	storiesDir := t.TempDir()
	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()
	createStoryFixtures(t, storiesDir, learningDir)
	createFlashcardFixtures(t, flashcardsDir, learningDir)
	svc := NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(openaiClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	return svc, learningDir
}

// ---------- LoadNotebookSummaries ----------

func TestService_LoadNotebookSummaries_Empty(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc := newTestService(t, mock_inference.NewMockClient(ctrl))

	summaries, err := svc.LoadNotebookSummaries(0, false)
	require.NoError(t, err)
	assert.Empty(t, summaries)
}

func TestService_LoadNotebookSummaries_WithFixtures(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, _ := newTestServiceWithFixtures(t, mock_inference.NewMockClient(ctrl))

	summaries, err := svc.LoadNotebookSummaries(0, false)
	require.NoError(t, err)
	require.Len(t, summaries, 2)

	summaryMap := make(map[string]NotebookSummary)
	for _, s := range summaries {
		summaryMap[s.NotebookID] = s
	}

	storySummary, ok := summaryMap["test-story"]
	require.True(t, ok)
	assert.Equal(t, "Test Story", storySummary.Name)
	// Only misunderstood answers in fixture → no words with correct answers → ReviewCount=0
	assert.Equal(t, 0, storySummary.ReviewCount)
	// Only misunderstood answers in fixture → no words eligible for reverse quiz
	assert.Equal(t, 0, storySummary.ReverseReviewCount)
	// VocabularyCount is STRUCTURAL: the scene has one definition
	// ("preposterous"), so it is 1 even though ReviewCount is 0. This is
	// what keeps a with-vocabulary notebook on the Vocabulary tab
	// regardless of studied/due state (decoupled from ReviewCount).
	assert.Equal(t, 1, storySummary.VocabularyCount)

	vocabSummary, ok := summaryMap["test-vocab"]
	require.True(t, ok)
	assert.Equal(t, "Test Vocabulary", vocabSummary.Name)
	// Flashcard fixture has serendipity with only a misunderstood
	// freeform log → no correct answer → ReviewCount=0. Previously
	// FilterFlashcardNotebooks lacked the has-correct gate and this
	// asserted 1 (the bug the user reported); the fix aligns flashcards
	// with story notebooks.
	assert.Equal(t, 0, vocabSummary.ReviewCount)
	assert.Equal(t, 0, vocabSummary.ReverseReviewCount)
	// One flashcard card → structural VocabularyCount 1 despite ReviewCount 0.
	assert.Equal(t, 1, vocabSummary.VocabularyCount)
}

// The standalone etymology-origin quiz was removed, but etymology notebooks
// must stay browsable from the Learn hub's Etymology tab. LoadNotebookSummaries
// therefore still lists each etymology notebook with Kind "Etymology" and its
// origin count so the frontend can render the browse link.
func TestService_LoadNotebookSummaries_IncludesEtymologyNotebooks(t *testing.T) {
	etymDir := t.TempDir()
	learningDir := t.TempDir()
	require.NoError(t, os.MkdirAll(learningDir, 0755))

	book := filepath.Join(etymDir, "word-roots")
	require.NoError(t, os.MkdirAll(book, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(book, "index.yml"), []byte(`id: word-roots
kind: Etymology
name: Word Roots
notebooks:
  - ./s1.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(book, "s1.yml"), []byte(`metadata:
  title: "Session 1"
origins:
  - origin: "graph"
    type: root
    language: Greek
    meaning: to write
  - origin: "tele"
    type: prefix
    language: Greek
    meaning: far
`), 0644))

	svc := NewService(config.NotebooksConfig{
		EtymologyDirectories:   []string{etymDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(gomock.NewController(t))), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	summaries, err := svc.LoadNotebookSummaries(0, false)
	require.NoError(t, err)

	var etym *NotebookSummary
	for i := range summaries {
		if summaries[i].NotebookID == "word-roots" {
			etym = &summaries[i]
		}
	}
	require.NotNil(t, etym, "etymology notebook must still be listed for browsing")
	assert.Equal(t, "Word Roots", etym.Name)
	assert.Equal(t, "Etymology", etym.Kind)
	assert.Equal(t, 2, etym.EtymologyReviewCount)
}

func TestService_LoadNotebookSummaries_ReverseReviewCount(t *testing.T) {
	ctrl := gomock.NewController(t)
	storiesDir := t.TempDir()
	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()

	// Story with one word that has a correct answer (eligible for reverse)
	storyDir := filepath.Join(storiesDir, "my-story")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: my-story
name: My Story
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Episode 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "Scene 1"
      conversations:
        - speaker: "Bob"
          quote: "He lost his temper completely."
      definitions:
        - expression: "lose one's temper"
          meaning: "to become very angry"
        - expression: "break the ice"
          meaning: "to initiate social interaction"
`), 0644))
	// Learning history: "lose one's temper" has a correct answer, "break the ice" does not
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "my-story.yml"), []byte(`- metadata:
    notebook_id: my-story
    title: "Episode 1"
  scenes:
    - metadata:
        title: "Scene 1"
      expressions:
        - expression: "lose one's temper"
          learned_logs:
            - status: "usable"
              learned_at: "2025-01-14"
              interval_days: 1
              quiz_type: "freeform"
        - expression: "break the ice"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0644))

	// Flashcard with one word that has a correct answer
	vocabDir := filepath.Join(flashcardsDir, "my-vocab")
	require.NoError(t, os.MkdirAll(vocabDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "index.yml"), []byte(`id: my-vocab
name: My Vocab
notebooks:
  - ./cards.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "cards.yml"), []byte(`- title: "Common Phrases"
  date: 2025-01-15T00:00:00Z
  cards:
    - expression: "serendipity"
      meaning: "a fortunate discovery by accident"
    - expression: "ephemeral"
      meaning: "lasting for a very short time"
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "my-vocab.yml"), []byte(`- metadata:
    notebook_id: my-vocab
    title: "Common Phrases"
    type: "flashcard"
  expressions:
    - expression: "serendipity"
      learned_logs:
        - status: "usable"
          learned_at: "2025-01-14"
          interval_days: 1
          quiz_type: "freeform"
    - expression: "ephemeral"
      learned_logs:
        - status: "misunderstood"
          learned_at: "2025-01-14"
          quiz_type: "freeform"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	summaries, err := svc.LoadNotebookSummaries(0, false)
	require.NoError(t, err)

	summaryMap := make(map[string]NotebookSummary)
	for _, s := range summaries {
		summaryMap[s.NotebookID] = s
	}

	storySummary := summaryMap["my-story"]
	assert.Equal(t, 1, storySummary.ReviewCount, "only the word with a correct answer is counted")
	assert.Equal(t, 1, storySummary.ReverseReviewCount, "only the word with a correct answer is eligible for reverse")

	vocabSummary := summaryMap["my-vocab"]
	// Same gate applies to flashcards as stories: ephemeral has only a
	// misunderstood log → not counted. Only serendipity (correct, usable)
	// makes ReviewCount.
	assert.Equal(t, 1, vocabSummary.ReviewCount)
	assert.Equal(t, 1, vocabSummary.ReverseReviewCount, "only the word with a correct answer is eligible for reverse")
}

func TestService_LoadNotebookSummaries_LearningHistoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	learningDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "broken.yml"), []byte("{{invalid yaml"), 0644))

	svc := NewService(config.NotebooksConfig{
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	_, err := svc.LoadNotebookSummaries(0, false)
	require.Error(t, err)
}

// ---------- LoadCards ----------

func TestService_LoadCards_StoryNotebook(t *testing.T) {
	ctrl := gomock.NewController(t)
	storiesDir := t.TempDir()
	learningDir := t.TempDir()
	createStoryFixtures(t, storiesDir, learningDir)

	svc := NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"test-story"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	assert.Equal(t, "preposterous", cards[0].Entry)
	assert.Equal(t, "contrary to reason or common sense", cards[0].Meaning)
	assert.Equal(t, "test-story", cards[0].NotebookName)
	assert.Equal(t, "Chapter One", cards[0].StoryTitle)
	assert.Equal(t, "Opening", cards[0].SceneTitle)
	assert.NotEmpty(t, cards[0].Examples)
}

func TestService_LoadCards_FlashcardNotebook(t *testing.T) {
	ctrl := gomock.NewController(t)
	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()
	createFlashcardFixtures(t, flashcardsDir, learningDir)

	svc := NewService(config.NotebooksConfig{
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"test-vocab"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	assert.Equal(t, "serendipity", cards[0].Entry)
	assert.Equal(t, "a fortunate discovery by accident", cards[0].Meaning)
	assert.Equal(t, "test-vocab", cards[0].NotebookName)
	assert.Equal(t, "flashcards", cards[0].StoryTitle)
	assert.Empty(t, cards[0].SceneTitle)
	require.Len(t, cards[0].Examples, 1)
	assert.Equal(t, "It was pure serendipity that they met.", cards[0].Examples[0].Text)
}

// TestService_LoadCards_FlashcardHighlight pins the forward path: a per-example
// {text, highlight} carries the exact surface word (an irregular inflection the
// lemma can't derive) all the way onto the standard-quiz Card so the frontend
// can bold it.
func TestService_LoadCards_FlashcardHighlight(t *testing.T) {
	ctrl := gomock.NewController(t)
	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()

	vocabDir := filepath.Join(flashcardsDir, "irregulars")
	require.NoError(t, os.MkdirAll(vocabDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "index.yml"), []byte(`id: irregulars
name: Irregular Verbs
notebooks:
  - ./cards.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "cards.yml"), []byte(`- title: "Past Tense"
  date: 2025-01-15T00:00:00Z
  cards:
    - expression: "go"
      meaning: "to move or travel"
      examples:
        - text: "She went home early yesterday."
          highlight: "went"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"irregulars"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	require.Len(t, cards[0].Examples, 1)
	assert.Equal(t, "She went home early yesterday.", cards[0].Examples[0].Text)
	assert.Equal(t, "went", cards[0].Examples[0].Highlight)
}

// TestService_LoadCards_FlashcardNotebook_HidesFreeformWrongWhenNotIncludingUnstudied
// pins the gate: a flashcard the user only ever freeform-failed (no
// correct answer anywhere) must NOT appear in the standard quiz unless
// the user enables "Include unstudied words". The previous filter
// always served misunderstood words, contradicting the rule that
// applies to story notebooks.
func TestService_LoadCards_FlashcardNotebook_HidesFreeformWrongWhenNotIncludingUnstudied(t *testing.T) {
	ctrl := gomock.NewController(t)
	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()

	vocabDir := filepath.Join(flashcardsDir, "fail-vocab")
	require.NoError(t, os.MkdirAll(vocabDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "index.yml"), []byte(`id: fail-vocab
name: Fail Vocab
notebooks:
  - ./cards.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "cards.yml"), []byte(`- title: "Basic Words"
  date: 2025-01-15T00:00:00Z
  cards:
    - expression: "serendipity"
      meaning: "a fortunate discovery by accident"
`), 0644))
	// Freeform answered — but with status=misunderstood. No correct
	// answer recorded anywhere.
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "fail-vocab.yml"), []byte(`- metadata:
    notebook_id: fail-vocab
    title: "Basic Words"
    type: "flashcard"
  expressions:
    - expression: "serendipity"
      learned_logs:
        - status: "misunderstood"
          learned_at: "2025-01-14"
          quiz_type: "freeform"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	// includeUnstudied=false: must NOT appear.
	cards, err := svc.LoadCards(0, []string{"fail-vocab"}, false, nil)
	require.NoError(t, err)
	assert.Empty(t, cards, "flashcard with only freeform-failed history must not appear when includeUnstudied=false")

	// includeUnstudied=true: appears as expected.
	cards, err = svc.LoadCards(0, []string{"fail-vocab"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	assert.Equal(t, "serendipity", cards[0].Entry)
}

// TestService_LoadCards_DefinitionsBook_HidesFreeformWrongWhenNotIncludingUnstudied
// is the definitions-only counterpart of the flashcard test. The
// previous needsDefinitionReview gate only checked HasFreeformAnswer;
// a freeform-failed word would still leak into the standard quiz.
func TestService_LoadCards_DefinitionsBook_HidesFreeformWrongWhenNotIncludingUnstudied(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir := t.TempDir()
	learningDir := t.TempDir()

	bookDir := filepath.Join(defsDir, "fail-defs")
	require.NoError(t, os.MkdirAll(bookDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: fail-defs
notebooks:
  - ./session1.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          meaning: "to start social interaction"
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "fail-defs.yml"), []byte(`- metadata:
    notebook_id: fail-defs
    title: "Session 1"
  scenes:
    - metadata:
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"fail-defs"}, false, nil)
	require.NoError(t, err)
	assert.Empty(t, cards, "definitions-only word with only freeform-failed history must not appear when includeUnstudied=false")
}

// TestService_LoadCards_DefinitionsBook_StudiedWordRespectsSREvenWithoutFreeform
// pins the egotist-style bug. A word with correct standard/reverse
// history but no freeform answer must still be gated by its SR
// interval, regardless of the includeUnstudied toggle. The previous
// needsDefinitionReview gate short-circuited to includeUnstudied
// whenever HasFreeformAnswer was false, which meant any word the user
// had answered correctly only in standard or reverse mode was re-asked
// on every quiz session as long as the toggle was on — bypassing SR
// entirely. The fix: studied words (any correct answer in any
// direction) defer to NeedsForwardReview / NeedsReverseReview; the
// toggle only gates pristine words.
func TestService_LoadCards_DefinitionsBook_StudiedWordRespectsSREvenWithoutFreeform(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir := t.TempDir()
	learningDir := t.TempDir()

	bookDir := filepath.Join(defsDir, "studied-defs")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: studied-defs
notebooks:
  - ./session1.yml
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          meaning: "to start social interaction"
`), 0o644))
	// Word has a correct standard-quiz answer with interval_days=7, dated
	// just one day ago. No freeform answer, no reverse answer. SR says
	// next review is 6 days from now — the quiz must NOT include it,
	// even with includeUnstudied=true.
	yesterday := time.Now().Add(-24 * time.Hour).Format("2006-01-02T15:04:05Z07:00")
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "studied-defs.yml"), []byte(`- metadata:
    notebook_id: studied-defs
    title: "Session 1"
  scenes:
    - metadata:
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          learned_logs:
            - status: "understood"
              learned_at: "`+yesterday+`"
              quality: 4
              quiz_type: "notebook"
              interval_days: 7
`), 0o644))

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"studied-defs"}, false, nil)
	require.NoError(t, err)
	assert.Empty(t, cards, "studied word inside its SR interval must not appear with includeUnstudied=false")

	cards, err = svc.LoadCards(0, []string{"studied-defs"}, true, nil)
	require.NoError(t, err)
	assert.Empty(t, cards, "includeUnstudied=true must NOT override SR for studied words — only pristine words are gated by the toggle")

	reverseCards, err := svc.LoadReverseCards(0, []string{"studied-defs"}, false, true, nil)
	require.NoError(t, err)
	// Reverse quiz: ReverseLogs is empty, so the word IS due in reverse
	// (NeedsReverseReview returns true on empty logs). Studied path
	// applies because the standard correct answer makes it studied.
	assert.Len(t, reverseCards, 1, "studied word with empty reverse logs is due in reverse regardless of toggle")
}

// TestService_LoadCards_DefinitionsBook_IncludeUnstudiedLoadsUnstudiedWords
// pins the fix for the user-reported "only 30 words in Word Power Made
// Easy even with Include unstudied on" bug. Definitions-only books
// ignored includeUnstudied entirely: loadDefinitionCards gated every
// word behind needsDefinitionReview, which excludes words that have no
// history or haven't cleared the freeform/correct gate. So the standard
// quiz only ever loaded the freeform-cleared, due subset regardless of
// the toggle. With includeUnstudied=true, never-seen words and
// freeform-failed words must now load.
func TestService_LoadCards_DefinitionsBook_IncludeUnstudiedLoadsUnstudiedWords(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir := t.TempDir()
	learningDir := t.TempDir()

	bookDir := filepath.Join(defsDir, "mixed-defs")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: mixed-defs
notebooks:
  - ./session1.yml
`), 0o644))
	// Two words: one never studied (no history), one freeform-failed.
	// Neither is eligible without includeUnstudied.
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          meaning: "to start social interaction"
        - expression: "lose your temper"
          meaning: "to become angry"
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "mixed-defs.yml"), []byte(`- metadata:
    notebook_id: mixed-defs
    title: "Session 1"
  scenes:
    - metadata:
        title: "common idioms"
      expressions:
        - expression: "lose your temper"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0o644))

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	// Without the toggle: neither word is eligible.
	due, err := svc.LoadCards(0, []string{"mixed-defs"}, false, nil)
	require.NoError(t, err)
	assert.Empty(t, due, "no word is eligible without includeUnstudied")

	// With the toggle: both the never-studied and freeform-failed word
	// must load.
	all, err := svc.LoadCards(0, []string{"mixed-defs"}, true, nil)
	require.NoError(t, err)
	assert.Len(t, all, 2,
		"includeUnstudied must load both the never-seen and the freeform-failed word")

	// The summary count must agree with the loaded card count so the
	// quiz start page badge isn't misleading.
	summaries, err := svc.LoadNotebookSummaries(0, true)
	require.NoError(t, err)
	var book *NotebookSummary
	for i := range summaries {
		if summaries[i].NotebookID == "mixed-defs" {
			book = &summaries[i]
			break
		}
	}
	require.NotNil(t, book, "mixed-defs must appear in summaries when includeUnstudied=true")
	assert.Equal(t, 2, book.ReviewCount,
		"summary ReviewCount with includeUnstudied must match the 2 cards LoadCards returns")
}

// makeDefinitionsBookSkipFixture writes a definitions-only book with
// one expression "break the ice" plus a learning_history that marks
// the expression skipped from one or more quiz types. The eligibility
// gates (HasFreeformAnswer, HasAnyCorrectAnswer) are satisfied by a
// `usable` freeform log so we can be sure the skip check is what
// filters the word out, not the eligibility prerequisites.
func makeDefinitionsBookSkipFixture(t *testing.T, skippedAt string) (defsDir, learningDir string) {
	t.Helper()
	defsDir = t.TempDir()
	learningDir = t.TempDir()

	bookDir := filepath.Join(defsDir, "skip-defs")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: skip-defs
notebooks:
  - ./session1.yml
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          meaning: "to start social interaction"
`), 0o644))

	// The learning-history scene title matches the HUMAN scene title
	// ("common idioms") because the quiz now reads definitions through
	// GetDefinitionsNotesByTitle — the same human-title keying the
	// notebook-detail page and the skip-write path use. (Pre-fix the
	// loader keyed by "__index_N"; that split skips and logs across two
	// scene entries, which is the bug this convergence resolves.)
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "skip-defs.yml"), []byte(`- metadata:
    notebook_id: skip-defs
    title: "Session 1"
  scenes:
    - metadata:
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          learned_logs:
            - status: "usable"
              learned_at: "2025-01-14T10:00:00Z"
              quality: 4
              interval_days: 7
              quiz_type: "freeform"
          reverse_logs:
            - status: "understood"
              learned_at: "2025-01-15T10:00:00Z"
              quality: 4
              interval_days: 1
              quiz_type: "reverse"
          skipped_at:
`+skippedAt), 0o644))
	return defsDir, learningDir
}

// TestService_LoadCards_DefinitionsBook_RespectsNotebookSkip pins the
// behaviour that motivated the loadDefinitionCards skip-gate fix. A
// word skipped from the `notebook` quiz type must not appear in
// LoadCards results for a definitions-only book — the gate was missing
// before, so a user-skipped word kept reappearing in standard quizzes.
func TestService_LoadCards_DefinitionsBook_RespectsNotebookSkip(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir, learningDir := makeDefinitionsBookSkipFixture(t,
		`            notebook: "2025-01-20T10:00:00Z"`+"\n")

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"skip-defs"}, true, nil)
	require.NoError(t, err)
	assert.Empty(t, cards, "definitions-only word with notebook skip must not appear in LoadCards")
}

// TestService_LoadReverseCards_DefinitionsBook_RespectsReverseSkip is
// the regression test for the bug user-reported on 2026-05-24: "verb"
// skipped from reverse, yet the reverse quiz still served it. The
// loadDefinitionReverseCards function used to ignore SkippedAt entirely.
func TestService_LoadReverseCards_DefinitionsBook_RespectsReverseSkip(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir, learningDir := makeDefinitionsBookSkipFixture(t,
		`            reverse: "2025-01-20T10:00:00Z"`+"\n")

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadReverseCards(0, []string{"skip-defs"}, false, false, nil)
	require.NoError(t, err)
	assert.Empty(t, cards, "definitions-only word with reverse skip must not appear in LoadReverseCards")
}

// TestService_LoadReverseCards_DefinitionsBook_IncludeUnstudied is the
// reverse-quiz companion to the standard-quiz fix: definitions-only
// books ignored includeUnstudied in reverse mode too, so the reverse
// quiz never surfaced never-studied or not-yet-freeform-cleared words
// even with the toggle on. With includeUnstudied=true both must load;
// a reverse-skipped word stays excluded regardless of the toggle.
func TestService_LoadReverseCards_DefinitionsBook_IncludeUnstudied(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir := t.TempDir()
	learningDir := t.TempDir()

	bookDir := filepath.Join(defsDir, "mixed-rev")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: mixed-rev
notebooks:
  - ./session1.yml
`), 0o644))
	// Two never-studied words (no history) — neither eligible without
	// the toggle, both eligible with it.
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          meaning: "to start social interaction"
        - expression: "lose your temper"
          meaning: "to become angry"
`), 0o644))

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	due, err := svc.LoadReverseCards(0, []string{"mixed-rev"}, false, false, nil)
	require.NoError(t, err)
	assert.Empty(t, due, "no reverse card is eligible without includeUnstudied")

	all, err := svc.LoadReverseCards(0, []string{"mixed-rev"}, false, true, nil)
	require.NoError(t, err)
	assert.Len(t, all, 2,
		"includeUnstudied must load both never-studied words into the reverse quiz")

	// Summary reverse count must agree with the loaded reverse-card count.
	summaries, err := svc.LoadNotebookSummaries(0, true)
	require.NoError(t, err)
	var book *NotebookSummary
	for i := range summaries {
		if summaries[i].NotebookID == "mixed-rev" {
			book = &summaries[i]
			break
		}
	}
	require.NotNil(t, book)
	assert.Equal(t, 2, book.ReverseReviewCount,
		"summary ReverseReviewCount with includeUnstudied must match the 2 reverse cards loaded")
}

// TestService_LoadCards_DefinitionsBook_SurfacesExamples verifies that a
// definitions-book (incl. etymology-derived) word's `examples:` sentences
// reach the standard quiz Card (forward) and the reverse Card's masked
// Contexts (reverse). Before the fix, loadDefinitionCards never read
// note.Examples (Card.Examples stayed nil) and loadDefinitionReverseCards
// built no Contexts, so definitions words showed no example sentence while
// flashcard words did.
func TestService_LoadCards_DefinitionsBook_SurfacesExamples(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir := t.TempDir()
	learningDir := t.TempDir()

	const example = "His grasp of the language was barely passable at first, but it improved."

	bookDir := filepath.Join(defsDir, "examples-defs")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: examples-defs
notebooks:
  - ./session1.yml
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "roots"
      expressions:
        - expression: "passable"
          meaning: "good enough, but not excellent"
          examples:
            - "`+example+`"
`), 0o644))

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	// Forward: the standard quiz Card must carry the example sentence.
	cards, err := svc.LoadCards(0, []string{"examples-defs"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	require.Len(t, cards[0].Examples, 1,
		"definitions-book word must surface its example sentence (was nil before the fix)")
	assert.Equal(t, example, cards[0].Examples[0].Text)

	// Reverse: the reverse Card must carry a masked context built from the
	// same example, with the expression masked out.
	reverse, err := svc.LoadReverseCards(0, []string{"examples-defs"}, false, true, nil)
	require.NoError(t, err)
	require.Len(t, reverse, 1)
	require.Len(t, reverse[0].Contexts, 1,
		"definitions-book reverse card must build masked contexts (was empty before the fix)")
	assert.Equal(t, example, reverse[0].Contexts[0].Context)
	assert.NotContains(t, strings.ToLower(reverse[0].Contexts[0].MaskedContext), "passable",
		"the expression must be masked out of the reverse context")
	assert.Contains(t, reverse[0].Contexts[0].MaskedContext, "______",
		"masking must replace the expression with the blank marker")
}

// TestService_LoadDefinitionWords_RespectsFreeformSkip exercises the
// freeform side of the same fix. The free-form loader received no
// learning histories and never consulted SkippedAt before this PR.
func TestService_LoadDefinitionWords_RespectsFreeformSkip(t *testing.T) {
	defsDir, learningDir := makeDefinitionsBookSkipFixture(t,
		`            freeform: "2025-01-20T10:00:00Z"`+"\n")

	reader, err := notebook.NewReader(nil, nil, nil, []string{defsDir}, nil, nil)
	require.NoError(t, err)
	histories, err := notebook.NewLearningHistories(learningDir)
	require.NoError(t, err)

	cards := loadDefinitionWords(reader, "skip-defs", nil, histories)
	assert.Empty(t, cards, "definitions-only word with freeform skip must not appear in freeform cards")
}

func TestService_LoadCards_MultipleNotebooks(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc, _ := newTestServiceWithFixtures(t, mock_inference.NewMockClient(ctrl))

	cards, err := svc.LoadCards(0, []string{"test-story", "test-vocab"}, true, nil)
	require.NoError(t, err)
	assert.Len(t, cards, 2)
}

func TestService_LoadCards_NotFoundError(t *testing.T) {
	ctrl := gomock.NewController(t)
	svc := newTestService(t, mock_inference.NewMockClient(ctrl))

	_, err := svc.LoadCards(0, []string{"non-existent"}, true, nil)
	require.Error(t, err)
	var notFoundErr *NotFoundError
	require.ErrorAs(t, err, &notFoundErr)
	assert.Equal(t, "non-existent", notFoundErr.NotebookID)
}

func TestService_LoadCards_DefinitionFieldUsedAsEntry(t *testing.T) {
	ctrl := gomock.NewController(t)
	storiesDir := t.TempDir()
	learningDir := t.TempDir()

	storyDir := filepath.Join(storiesDir, "test-story")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: test-story
name: Test Story
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Chapter One"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "Opening"
      conversations:
        - speaker: "Alice"
          quote: "He ran away quickly."
      definitions:
        - expression: "run"
          definition: "ran"
          meaning: "to move swiftly on foot"
`), 0644))
	// Word must have a freeform answer to be eligible for standard quiz.
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "test-story.yml"), []byte(`- metadata:
    notebook_id: test-story
    title: "Chapter One"
  scenes:
    - metadata:
        title: "Opening"
      expressions:
        - expression: "run"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"test-story"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1)
	assert.Equal(t, "ran", cards[0].Entry)
}

func TestService_LoadNotebookSummaries_SectionCounts(t *testing.T) {
	ctrl := gomock.NewController(t)
	storiesDir := t.TempDir()
	learningDir := t.TempDir()

	storyDir := filepath.Join(storiesDir, "two-eps")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: two-eps
name: Two Episodes
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Episode 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "Scene A"
      conversations:
        - speaker: "Alice"
          quote: "Time to break the ice."
      definitions:
        - expression: "break the ice"
          meaning: "to start social interaction"
- event: "Episode 2"
  date: 2025-01-16T00:00:00Z
  scenes:
    - scene: "Scene B"
      conversations:
        - speaker: "Bob"
          quote: "Don't lose your temper now."
        - speaker: "Bob"
          quote: "It's a piece of cake."
      definitions:
        - expression: "lose temper"
          meaning: "to become angry"
        - expression: "piece of cake"
          meaning: "something easy"
`), 0644))
	// Both expressions in episode 2 are eligible (have correct freeform
	// answers); episode 1's expression is not yet learned.
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "two-eps.yml"), []byte(`- metadata:
    notebook_id: two-eps
    title: "Episode 1"
  scenes:
    - metadata:
        title: "Scene A"
      expressions:
        - expression: "break the ice"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
- metadata:
    notebook_id: two-eps
    title: "Episode 2"
  scenes:
    - metadata:
        title: "Scene B"
      expressions:
        - expression: "lose temper"
          learned_logs:
            - status: "understood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
        - expression: "piece of cake"
          learned_logs:
            - status: "understood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	summaries, err := svc.LoadNotebookSummaries(0, false)
	require.NoError(t, err)
	require.Len(t, summaries, 1)
	require.Len(t, summaries[0].Sections, 2)

	// Sections must be in document order.
	assert.Equal(t, "Episode 1", summaries[0].Sections[0].Title)
	assert.Equal(t, "Episode 2", summaries[0].Sections[1].Title)

	// Episode 1 has no eligible (freeform-correct) words yet.
	assert.Equal(t, 0, summaries[0].Sections[0].ReviewCount, "ep1 word still misunderstood")
	// Episode 2 has two eligible words.
	assert.Equal(t, 2, summaries[0].Sections[1].ReviewCount, "ep2 has two eligible words")

	// Reverse counts likewise reflect per-section eligibility.
	assert.Equal(t, 0, summaries[0].Sections[0].ReverseReviewCount)
	assert.Equal(t, 2, summaries[0].Sections[1].ReverseReviewCount)

	// Per-section counts add up to the notebook-level total.
	totalReview := summaries[0].Sections[0].ReviewCount + summaries[0].Sections[1].ReviewCount
	assert.Equal(t, summaries[0].ReviewCount, totalReview)
}

func TestService_LoadCards_SectionFilter(t *testing.T) {
	ctrl := gomock.NewController(t)
	storiesDir := t.TempDir()
	learningDir := t.TempDir()

	storyDir := filepath.Join(storiesDir, "two-chapters")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: two-chapters
name: Two Chapters
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Chapter One"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "Opening"
      conversations:
        - speaker: "Alice"
          quote: "We need to break the ice."
      definitions:
        - expression: "break the ice"
          meaning: "to start social interaction"
- event: "Chapter Two"
  date: 2025-01-16T00:00:00Z
  scenes:
    - scene: "Closing"
      conversations:
        - speaker: "Bob"
          quote: "Don't lose your temper."
      definitions:
        - expression: "lose temper"
          meaning: "to become angry"
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "two-chapters.yml"), []byte(`- metadata:
    notebook_id: two-chapters
    title: "Chapter One"
  scenes:
    - metadata:
        title: "Opening"
      expressions:
        - expression: "break the ice"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
- metadata:
    notebook_id: two-chapters
    title: "Chapter Two"
  scenes:
    - metadata:
        title: "Closing"
      expressions:
        - expression: "lose temper"
          learned_logs:
            - status: "misunderstood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	all, err := svc.LoadCards(0, []string{"two-chapters"}, true, nil)
	require.NoError(t, err)
	require.Len(t, all, 2, "no filter returns both chapters")

	filtered, err := svc.LoadCards(0, []string{"two-chapters"}, true, map[string][]string{
		"two-chapters": {"Chapter Two"},
	})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "Chapter Two", filtered[0].StoryTitle)
	assert.Equal(t, "lose temper", filtered[0].Entry)
}

func TestService_LoadReverseCards_SectionFilter(t *testing.T) {
	ctrl := gomock.NewController(t)
	storiesDir := t.TempDir()
	learningDir := t.TempDir()

	storyDir := filepath.Join(storiesDir, "rev-chapters")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: rev-chapters
name: Reverse Chapters
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Chapter A"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "S1"
      conversations:
        - speaker: "X"
          quote: "Time to break the ice."
      definitions:
        - expression: "break the ice"
          meaning: "to start social interaction"
- event: "Chapter B"
  date: 2025-01-16T00:00:00Z
  scenes:
    - scene: "S2"
      conversations:
        - speaker: "Y"
          quote: "Try not to lose your temper."
      definitions:
        - expression: "lose temper"
          meaning: "to become angry"
`), 0644))
	// Both expressions need a correct freeform log to be reverse-eligible.
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "rev-chapters.yml"), []byte(`- metadata:
    notebook_id: rev-chapters
    title: "Chapter A"
  scenes:
    - metadata:
        title: "S1"
      expressions:
        - expression: "break the ice"
          learned_logs:
            - status: "understood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
- metadata:
    notebook_id: rev-chapters
    title: "Chapter B"
  scenes:
    - metadata:
        title: "S2"
      expressions:
        - expression: "lose temper"
          learned_logs:
            - status: "understood"
              learned_at: "2025-01-14"
              quiz_type: "freeform"
`), 0644))

	svc := NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	filtered, err := svc.LoadReverseCards(0, []string{"rev-chapters"}, false, false, map[string][]string{
		"rev-chapters": {"Chapter A"},
	})
	require.NoError(t, err)
	require.Len(t, filtered, 1)
	assert.Equal(t, "Chapter A", filtered[0].StoryTitle)
	assert.Equal(t, "break the ice", filtered[0].Expression)
}

// ---------- GradeNotebookAnswer ----------

func TestService_GradeNotebookAnswer_Correct(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{
		Entry:   "preposterous",
		Meaning: "contrary to reason",
	}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "preposterous",
					Meaning:    "contrary to reason",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "Good answer", Quality: 4},
					},
				},
			},
		}, nil,
	)

	result, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "contrary to reason", 1000)
	require.NoError(t, err)
	assert.True(t, result.Correct)
	assert.Equal(t, "Good answer", result.Reason)
	assert.Equal(t, 4, result.Quality)
}

func TestService_GradeNotebookAnswer_Incorrect(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{
		Entry:   "serendipity",
		Meaning: "a fortunate discovery by accident",
	}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Reason: "Wrong meaning", Quality: 1},
					},
				},
			},
		}, nil,
	)

	result, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "wrong answer", 1000)
	require.NoError(t, err)
	assert.False(t, result.Correct)
	// The model's bare reason is kept, and the expected meaning is appended so
	// the learner always sees what a correct answer should have been.
	assert.Contains(t, result.Reason, "Wrong meaning")
	assert.Contains(t, strings.ToLower(result.Reason), strings.ToLower(card.Meaning))
	assert.Equal(t, 1, result.Quality)
}

func TestService_GradeNotebookAnswer_InferenceError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{Entry: "preposterous"}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{}, assert.AnError,
	)

	_, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "some answer", 1000)
	require.Error(t, err)
}

func TestService_GradeNotebookAnswer_NoResults(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{Entry: "preposterous"}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{Answers: nil}, nil,
	)

	_, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "some answer", 1000)
	require.Error(t, err)
}

// TestService_GradeNotebookAnswer_EmptyIsWrongWithoutLLM pins that an empty /
// whitespace-only recognition answer is graded incorrect DETERMINISTICALLY — the
// "unanswered → incorrect" path (quiz-ui-invariants U1). The mock asserts the
// inference client is NEVER called for a blank (Times(0)), so a blank can never
// be graded correct by the model. This is the Relearn "See answers" case.
func TestService_GradeNotebookAnswer_EmptyIsWrongWithoutLLM(t *testing.T) {
	for _, answer := range []string{"", "   ", "\t\n"} {
		t.Run("answer="+strconv.Quote(answer), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockClient := mock_inference.NewMockClient(ctrl)
			svc := newTestService(t, mockClient)

			mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Times(0)

			got, err := svc.GradeNotebookAnswer(context.Background(), 0, Card{Entry: "preposterous"}, answer, 1000)
			require.NoError(t, err)
			assert.False(t, got.Correct, "an empty recognition answer must be wrong")
		})
	}
}

// TestService_GradeNotebookAnswer_IncorrectReasonSurfacesExpected pins the
// "every incorrect verdict must say how to answer" contract: when the grader
// marks a recognition answer wrong with only a bare vagueness reason, the
// returned reason must still tell the learner the expected meaning. A reason
// that only asserts "too vague" with no corrective target must FAIL this test.
// GENERIC data per repo CLAUDE.md (not a real notebook word).
func TestService_GradeNotebookAnswer_IncorrectReasonSurfacesExpected(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{
		Entry:   "composure",
		Meaning: "a feeling of calm and quiet confidence",
	}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "composure",
					Meaning:    "a feeling of calm and quiet confidence",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: false, Reason: "too vague", Quality: 1},
					},
				},
			},
		}, nil,
	)

	result, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "a feeling", 1000)
	require.NoError(t, err)
	assert.False(t, result.Correct)
	assert.NotEmpty(t, result.Reason)
	// The reason must give the expected answer (quote the reference meaning),
	// not merely assert vagueness — otherwise the feedback is a dead end.
	assert.Contains(t, strings.ToLower(result.Reason), strings.ToLower(card.Meaning),
		"an incorrect reason must surface the expected meaning, not just call the answer vague")
}

// TestService_GradeNotebookAnswer_SubsetParaphraseIsCorrect guards the
// over-strict regression: an answer that uses part of / paraphrases the
// reference definition and is graded CORRECT by the model passes through as
// correct, and its reason is NOT polluted with an "expected answer" nag — that
// corrective target is appended only to INCORRECT verdicts. GENERIC data.
func TestService_GradeNotebookAnswer_SubsetParaphraseIsCorrect(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{
		Entry:   "composure",
		Meaning: "a feeling of calm and quiet confidence",
	}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "composure",
					Meaning:    "a feeling of calm and quiet confidence",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "captures the core concept", Quality: 4},
					},
				},
			},
		}, nil,
	)

	result, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "a feeling of calm", 1000)
	require.NoError(t, err)
	assert.True(t, result.Correct)
	assert.Equal(t, "captures the core concept", result.Reason)
	assert.NotContains(t, result.Reason, "Expected answer")
}

// TestEnsureActionableReason pins the reason safety net directly: an INCORRECT
// verdict always carries the expected meaning, a CORRECT verdict and a reason
// that already quotes the reference are left untouched, and a vagueness-only
// reason is forbidden (it gets the expected answer appended).
func TestEnsureActionableReason(t *testing.T) {
	const ref = "a feeling of calm and quiet confidence"
	tests := []struct {
		name             string
		correct          bool
		reason           string
		referenceMeaning string
		wantContains     string
		wantUnchanged    bool
	}{
		{
			name:             "incorrect vague reason gets expected answer appended",
			reason:           "too vague",
			referenceMeaning: ref,
			wantContains:     ref,
		},
		{
			name:             "incorrect empty reason becomes expected answer",
			reason:           "",
			referenceMeaning: ref,
			wantContains:     ref,
		},
		{
			name:             "incorrect reason already quoting reference is unchanged",
			reason:           "you gave only the general idea; the expected meaning is a feeling of calm and quiet confidence",
			referenceMeaning: ref,
			wantUnchanged:    true,
		},
		{
			name:             "correct reason is never touched",
			correct:          true,
			reason:           "exact match",
			referenceMeaning: ref,
			wantUnchanged:    true,
		},
		{
			name:          "no reference meaning leaves reason unchanged",
			reason:        "too vague",
			wantUnchanged: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := ensureActionableReason(tt.correct, tt.reason, tt.referenceMeaning)
			if tt.wantUnchanged {
				assert.Equal(t, tt.reason, got)
				return
			}
			assert.Contains(t, strings.ToLower(got), strings.ToLower(tt.wantContains))
		})
	}
}

// TestService_GradeReverseAnswer_EmptyIsWrongWithoutLLM is the reverse-quiz
// counterpart: an empty / whitespace-only produce-the-word answer is graded
// incorrect without a ValidateWordForm call.
func TestService_GradeReverseAnswer_EmptyIsWrongWithoutLLM(t *testing.T) {
	for _, answer := range []string{"", "   ", "\t\n"} {
		t.Run("answer="+strconv.Quote(answer), func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockClient := mock_inference.NewMockClient(ctrl)
			svc := newTestService(t, mockClient)

			mockClient.EXPECT().ValidateWordForm(gomock.Any(), gomock.Any()).Times(0)

			got, err := svc.GradeReverseAnswer(context.Background(), 0, ReverseCard{Expression: "liberty", Meaning: "freedom"}, answer, 1000)
			require.NoError(t, err)
			assert.False(t, got.Correct, "an empty reverse answer must be wrong")
		})
	}
}

// ---------- SaveResult ----------

func TestService_SaveResult_WritesFile(t *testing.T) {
	ctrl := gomock.NewController(t)
	learningDir := t.TempDir()
	svc := NewService(config.NotebooksConfig{
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	card := Card{
		NotebookName: "test-vocab",
		StoryTitle:   "flashcards",
		SceneTitle:   "",
		Entry:        "serendipity",
		Meaning:      "a fortunate discovery by accident",
	}

	err := svc.SaveResult(context.Background(), 0, card, GradeResult{Correct: true, Quality: 4}, 1000)
	require.NoError(t, err)

	historyPath := filepath.Join(learningDir, "test-vocab.yml")
	_, statErr := os.Stat(historyPath)
	assert.NoError(t, statErr)
}

func TestService_SaveResult_MalformedYAMLError(t *testing.T) {
	ctrl := gomock.NewController(t)
	learningDir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "test-notebook.yml"), []byte("{{invalid yaml"), 0644))

	svc := NewService(config.NotebooksConfig{
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	card := Card{
		NotebookName: "test-notebook",
		StoryTitle:   "flashcards",
		Entry:        "preposterous",
	}

	err := svc.SaveResult(context.Background(), 0, card, GradeResult{Correct: true, Quality: 4}, 1000)
	require.Error(t, err)
}

// makeConceptBookFixture writes a definitions-only book with one
// concept whose head ("smile" – stand-in for an actual entry) groups
// three derived forms. The head carries a correct freeform log so its
// SR-interval gate is the only thing controlling badge/loader output;
// the three member rows are absent — matching the post-MergeConcepts
// shape MergeConcepts produces in a real notebook.
func makeConceptBookFixture(t *testing.T, recentInterval int) (defsDir, learningDir string) {
	t.Helper()
	defsDir = t.TempDir()
	learningDir = t.TempDir()

	bookDir := filepath.Join(defsDir, "concept-book")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: concept-book
notebooks:
  - ./session1.yml
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          meaning: "to start social interaction"
        - expression: "ice breaker"
          meaning: "something that starts social interaction"
        - expression: "ice-breaking"
          meaning: "starting social interaction"
  concepts:
    - head: "break the ice"
      meaning: "to start social interaction"
      expressions:
        - "break the ice"
        - "ice breaker"
        - "ice-breaking"
`), 0o644))

	tomorrow := time.Now().UTC().Format("2006-01-02T15:04:05Z")
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "concept-book.yml"), []byte(`- metadata:
    notebook_id: concept-book
    title: "Session 1"
  scenes:
    - metadata:
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          learned_logs:
            - status: "understood"
              learned_at: "`+tomorrow+`"
              quality: 4
              interval_days: `+fmt.Sprint(recentInterval)+`
              quiz_type: "notebook"
          reverse_logs:
            - status: "understood"
              learned_at: "`+tomorrow+`"
              quality: 4
              interval_days: `+fmt.Sprint(recentInterval)+`
              quiz_type: "reverse"
`), 0o644))
	return defsDir, learningDir
}

// TestService_LoadNotebookSummaries_ConceptMembersFollowHead pins the
// post-MergeConcepts behaviour: when the head has a recent correct
// answer that's still inside its SR interval, the badge must show 0
// even though the source YAML still lists the two non-head members.
// Pre-fix, needsDefinitionReview missed the head's history when asked
// about a member's expression and returned includeUnstudied=true,
// inflating the badge by the member count for every concept.
func TestService_LoadNotebookSummaries_ConceptMembersFollowHead(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir, learningDir := makeConceptBookFixture(t, 30)

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	summaries, err := svc.LoadNotebookSummaries(0, true)
	require.NoError(t, err)
	var book *NotebookSummary
	for i := range summaries {
		if summaries[i].NotebookID == "concept-book" {
			book = &summaries[i]
			break
		}
	}
	// The book still lists (like story/flashcard notebooks — a definitions book
	// with nothing due must not silently disappear from the learner's list). The
	// invariant this test pins is the BADGE: a studied head inside its SR interval
	// makes the concept contribute 0 to the due count (it must not be inflated by
	// the non-head members the source YAML still lists).
	require.NotNil(t, book, "the book lists even when nothing is due")
	assert.Equal(t, 0, book.ReviewCount,
		"studied head inside SR interval; concept contributes 0 to the due badge")
	assert.Equal(t, 0, book.ReverseReviewCount, "reverse due count is also 0")
}

// TestService_LoadCards_DefinitionsBook_FamilyConceptUsesHeadRow pins the
// kind=family loader contract: exactly one card per concept, sourced
// from the head's OWN note row so the displayed (word, meaning) pair
// always agrees. Pre-fix, whichever member iterated first contributed
// its meaning while the answer was forced to the head, so the user
// saw e.g. cardiology paired with cardiologist's meaning.
func TestService_LoadCards_DefinitionsBook_FamilyConceptUsesHeadRow(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir := t.TempDir()
	learningDir := t.TempDir()

	bookDir := filepath.Join(defsDir, "concept-book")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: concept-book
notebooks:
  - ./session1.yml
`), 0o644))
	// Head and members have DIFFERENT meanings so the test fails loudly
	// if the loader picks a member's meaning instead of the head's.
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "common idioms"
      expressions:
        - expression: "break the ice"
          meaning: "to start a conversation in a social setting"
        - expression: "ice breaker"
          meaning: "a person or thing that initiates social interaction"
        - expression: "ice-breaking"
          meaning: "the act of initiating social interaction"
  concepts:
    - head: "break the ice"
      kind: family
      meaning: "starting social interaction"
      expressions:
        - "break the ice"
        - "ice breaker"
        - "ice-breaking"
`), 0o644))

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"concept-book"}, true, nil)
	require.NoError(t, err)
	require.Len(t, cards, 1, "family concept must collapse to one card at load time")
	assert.Equal(t, "break the ice", cards[0].Entry,
		"surviving card must be named for the head; saves under it land on the consolidated row")
	assert.Equal(t, "break the ice", cards[0].ConceptHead,
		"ConceptHead must be set so SaveResult redirects under the head")
	assert.Equal(t, "to start a conversation in a social setting", cards[0].Meaning,
		"Meaning must come from the head's own note row, not whichever member iterated first")

	reverse, err := svc.LoadReverseCards(0, []string{"concept-book"}, false, true, nil)
	require.NoError(t, err)
	require.Len(t, reverse, 1, "family concept reverse quiz must also surface one card")
	assert.Equal(t, "break the ice", reverse[0].Expression,
		"reverse card answer must be the head expression")
	assert.Equal(t, "to start a conversation in a social setting", reverse[0].Meaning,
		"reverse prompt must be the head's own meaning so prompt and answer match")
}

// TestService_LoadCards_DefinitionsBook_SynonymConceptKeepsMembers
// pins the kind=synonym contract: the concepts block groups expressions
// for the Family-chip display, but each member keeps its own card with
// its own meaning, and ConceptHead stays empty so SaveResult writes
// under the member (independent SR row per word). Identical contract
// applies to kind=antonym and kind=visualization.
func TestService_LoadCards_DefinitionsBook_SynonymConceptKeepsMembers(t *testing.T) {
	ctrl := gomock.NewController(t)
	defsDir := t.TempDir()
	learningDir := t.TempDir()

	bookDir := filepath.Join(defsDir, "synonym-book")
	require.NoError(t, os.MkdirAll(bookDir, 0o755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: synonym-book
notebooks:
  - ./session1.yml
`), 0o644))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "session1.yml"), []byte(`- metadata:
    title: "Session 1"
  scenes:
    - metadata:
        index: 0
        title: "feelings"
      expressions:
        - expression: "happy"
          meaning: "feeling pleasure or contentment"
        - expression: "joyful"
          meaning: "expressing great happiness"
        - expression: "cheerful"
          meaning: "noticeably pleasant in mood"
  concepts:
    - head: "happy"
      kind: synonym
      meaning: "shared meaning: experiencing positive emotion"
      expressions:
        - "happy"
        - "joyful"
        - "cheerful"
`), 0o644))

	svc := NewService(config.NotebooksConfig{
		DefinitionsDirectories: []string{defsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	cards, err := svc.LoadCards(0, []string{"synonym-book"}, true, nil)
	require.NoError(t, err)
	assert.Len(t, cards, 3, "synonym kind must keep one card per member, not collapse")
	gotByEntry := map[string]Card{}
	for _, c := range cards {
		gotByEntry[c.Entry] = c
	}
	for _, name := range []string{"happy", "joyful", "cheerful"} {
		c, ok := gotByEntry[name]
		require.True(t, ok, "expected a card for %q", name)
		assert.Empty(t, c.ConceptHead,
			"synonym member must not carry ConceptHead — saves would otherwise consolidate under happy")
		assert.Equal(t, []string{"happy", "joyful", "cheerful"}, c.ConceptMembers,
			"ConceptMembers stays populated for the Family chip even when SR isn't consolidated")
	}
	assert.Equal(t, "feeling pleasure or contentment", gotByEntry["happy"].Meaning,
		"each synonym card keeps its own row's meaning")
	assert.Equal(t, "expressing great happiness", gotByEntry["joyful"].Meaning)
}

// TestService_SaveResult_SynonymMemberWritesUnderMember pins the
// save-side contract for non-family concepts: ConceptHead is empty on
// these cards, so the log lands under the member's own expression.
func TestService_SaveResult_SynonymMemberWritesUnderMember(t *testing.T) {
	ctrl := gomock.NewController(t)
	learningDir := t.TempDir()

	svc := NewService(config.NotebooksConfig{
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	card := Card{
		NotebookName: "synonym-book",
		StoryTitle:   "Session 1",
		SceneTitle:   "feelings",
		Entry:        "joyful",
		// ConceptHead deliberately unset — synonym/antonym/visualization
		// concepts emit cards without it.
		Meaning: "expressing great happiness",
	}
	require.NoError(t, svc.SaveResult(context.Background(), 0, card,
		GradeResult{Correct: true, Quality: 4}, 1000))

	yamlBytes, err := os.ReadFile(filepath.Join(learningDir, "synonym-book.yml"))
	require.NoError(t, err)
	got := string(yamlBytes)
	assert.Contains(t, got, "expression: joyful",
		"log for a non-family-member card must land under the member itself")
	assert.NotContains(t, got, "expression: happy",
		"non-family concepts must not consolidate under the concept head")
}

// TestService_SaveResult_ConceptHeadRedirectsLog pins the save-side
// fix: when a Card carries ConceptHead, the log must land under the
// head expression in the YAML, not under card.Entry. Without this,
// every quiz answer for a member-named card recreated the per-member
// row that MergeConcepts purged.
func TestService_SaveResult_ConceptHeadRedirectsLog(t *testing.T) {
	ctrl := gomock.NewController(t)
	learningDir := t.TempDir()

	svc := NewService(config.NotebooksConfig{
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
		learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	card := Card{
		NotebookName: "concept-book",
		StoryTitle:   "Session 1",
		SceneTitle:   "common idioms",
		Entry:        "ice breaker", // member name (legacy code path)
		ConceptHead:  "break the ice",
		Meaning:      "to start social interaction",
	}
	require.NoError(t, svc.SaveResult(context.Background(), 0, card,
		GradeResult{Correct: true, Quality: 4}, 1000))

	yamlBytes, err := os.ReadFile(filepath.Join(learningDir, "concept-book.yml"))
	require.NoError(t, err)
	got := string(yamlBytes)
	assert.Contains(t, got, "expression: break the ice",
		"log must land under the concept head, not the member name")
	assert.NotContains(t, got, "expression: ice breaker",
		"member name must not appear as a separate row")
}

// ---------- helper functions (package-internal) ----------

func TestExtractAnswerResult(t *testing.T) {
	tests := []struct {
		name        string
		result      inference.AnswerMeaning
		wantCorrect bool
		wantReason  string
		wantQuality int
	}{
		{
			name:        "empty answers returns incorrect with quality 1",
			result:      inference.AnswerMeaning{AnswersForContext: nil},
			wantCorrect: false,
			wantReason:  "",
			wantQuality: 1,
		},
		{
			name: "correct answer extracts fields",
			result: inference.AnswerMeaning{
				AnswersForContext: []inference.AnswersForContext{
					{Correct: true, Reason: "Good answer", Quality: 5},
				},
			},
			wantCorrect: true,
			wantReason:  "Good answer",
			wantQuality: 5,
		},
		{
			name: "quality zero defaults to 4 for correct",
			result: inference.AnswerMeaning{
				AnswersForContext: []inference.AnswersForContext{
					{Correct: true, Reason: "OK", Quality: 0},
				},
			},
			wantCorrect: true,
			wantReason:  "OK",
			wantQuality: 4,
		},
		{
			name: "quality zero defaults to 1 for incorrect",
			result: inference.AnswerMeaning{
				AnswersForContext: []inference.AnswersForContext{
					{Correct: false, Reason: "Wrong", Quality: 0},
				},
			},
			wantCorrect: false,
			wantReason:  "Wrong",
			wantQuality: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			gotCorrect, gotReason, gotQuality := extractAnswerResult(tt.result)
			assert.Equal(t, tt.wantCorrect, gotCorrect)
			assert.Equal(t, tt.wantReason, gotReason)
			assert.Equal(t, tt.wantQuality, gotQuality)
		})
	}
}

func TestCountStoryDefinitions(t *testing.T) {
	tests := []struct {
		name    string
		stories []notebook.StoryNotebook
		want    int
	}{
		{
			name:    "empty stories",
			stories: nil,
			want:    0,
		},
		{
			name: "counts definitions across stories and scenes",
			stories: []notebook.StoryNotebook{
				{
					Scenes: []notebook.StoryScene{
						{Definitions: []notebook.Note{{Expression: "a"}, {Expression: "b"}}},
						{Definitions: []notebook.Note{{Expression: "c"}}},
					},
				},
				{
					Scenes: []notebook.StoryScene{
						{Definitions: []notebook.Note{{Expression: "d"}}},
					},
				},
			},
			want: 4,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := countStoryDefinitions(tt.stories)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestCountFlashcardCards(t *testing.T) {
	tests := []struct {
		name      string
		notebooks []notebook.FlashcardNotebook
		want      int
	}{
		{
			name:      "empty notebooks",
			notebooks: nil,
			want:      0,
		},
		{
			name: "counts cards across notebooks",
			notebooks: []notebook.FlashcardNotebook{
				{Cards: []notebook.Note{{Expression: "a"}, {Expression: "b"}}},
				{Cards: []notebook.Note{{Expression: "c"}}},
			},
			want: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := countFlashcardCards(tt.notebooks)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestBuildFromConversations(t *testing.T) {
	tests := []struct {
		name         string
		scene        notebook.StoryScene
		definition   notebook.Note
		wantExamples int
	}{
		{
			name: "skips empty quotes",
			scene: notebook.StoryScene{
				Conversations: []notebook.Conversation{
					{Speaker: "Alice", Quote: ""},
					{Speaker: "Bob", Quote: "This is absolutely preposterous."},
				},
			},
			definition:   notebook.Note{Expression: "preposterous", Meaning: "absurd"},
			wantExamples: 1,
		},
		{
			name: "skips non-matching quotes",
			scene: notebook.StoryScene{
				Conversations: []notebook.Conversation{
					{Speaker: "Alice", Quote: "Hello there."},
					{Speaker: "Bob", Quote: "Good morning."},
				},
			},
			definition:   notebook.Note{Expression: "preposterous", Meaning: "absurd"},
			wantExamples: 0,
		},
		{
			name: "matches multiple quotes containing expression",
			scene: notebook.StoryScene{
				Conversations: []notebook.Conversation{
					{Speaker: "Alice", Quote: "That is preposterous!"},
					{Speaker: "Bob", Quote: "I agree, totally preposterous."},
				},
			},
			definition:   notebook.Note{Expression: "preposterous", Meaning: "absurd"},
			wantExamples: 2,
		},
		{
			// Books carry prose as statements, not dialogue — the sentence with
			// the word must still be pulled as the example/context.
			name: "matches prose statements (book)",
			scene: notebook.StoryScene{
				Statements: []string{
					"The clerk was scrupulous about every entry.",
					"Nothing interesting happened here.",
				},
			},
			definition:   notebook.Note{Expression: "scrupulous", Meaning: "attentive to detail"},
			wantExamples: 1,
		},
		{
			// A chapter-sized scene can't flood one card: statement examples cap.
			name: "caps statement examples",
			scene: notebook.StoryScene{
				Statements: []string{
					"scrupulous one", "scrupulous two", "scrupulous three",
					"scrupulous four", "scrupulous five",
				},
			},
			definition:   notebook.Note{Expression: "scrupulous", Meaning: "attentive to detail"},
			wantExamples: 3,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			examples, contexts := buildFromConversations(&tt.scene, &tt.definition)
			assert.Len(t, examples, tt.wantExamples)
			assert.Len(t, contexts, tt.wantExamples)
		})
	}
}

func TestContainsExpression(t *testing.T) {
	tests := []struct {
		name       string
		textLower  string
		expression string
		definition string
		want       bool
	}{
		{
			name:       "matches expression",
			textLower:  "i need to comprehend this",
			expression: "comprehend",
			definition: "",
			want:       true,
		},
		{
			name:       "matches definition",
			textLower:  "he ran away quickly",
			expression: "run",
			definition: "ran",
			want:       true,
		},
		{
			name:       "no match",
			textLower:  "hello world",
			expression: "comprehend",
			definition: "",
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := containsExpression(tt.textLower, tt.expression, tt.definition)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestFindMatchingCards(t *testing.T) {
	cards := []FreeformCard{
		{
			Expression:         "jump down someone's throat",
			OriginalExpression: "jumped down my throat",
			Meaning:            "to speak sharply to someone",
		},
		{
			Expression:         "break the ice",
			OriginalExpression: "",
			Meaning:            "to initiate social interaction",
		},
		{
			Expression:         "lose one's temper",
			OriginalExpression: "lost her temper",
			Meaning:            "to become very angry",
		},
	}

	tests := []struct {
		name      string
		word      string
		wantCount int
		wantExpr  string
	}{
		{
			name:      "matches canonical expression",
			word:      "break the ice",
			wantCount: 1,
			wantExpr:  "break the ice",
		},
		{
			name:      "matches original expression from story text",
			word:      "jumped down my throat",
			wantCount: 1,
			wantExpr:  "jump down someone's throat",
		},
		{
			name:      "case insensitive match on canonical",
			word:      "Break The Ice",
			wantCount: 1,
			wantExpr:  "break the ice",
		},
		{
			name:      "case insensitive match on original",
			word:      "Lost Her Temper",
			wantCount: 1,
			wantExpr:  "lose one's temper",
		},
		{
			name:      "no match",
			word:      "spill the beans",
			wantCount: 0,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := findMatchingCards(cards, tt.word)
			assert.Len(t, got, tt.wantCount)
			if tt.wantCount > 0 {
				assert.Equal(t, tt.wantExpr, got[0].Expression)
			}
		})
	}
}

func TestDeduplicateReverseCards(t *testing.T) {
	tests := []struct {
		name      string
		cards     []ReverseCard
		wantCount int
		validate  func(t *testing.T, result []ReverseCard)
	}{
		{
			name:      "empty input",
			cards:     []ReverseCard{},
			wantCount: 0,
		},
		{
			name: "no duplicates",
			cards: []ReverseCard{
				{Expression: "break the ice", Meaning: "to initiate conversation"},
				{Expression: "lose one's temper", Meaning: "to become very angry"},
			},
			wantCount: 2,
		},
		{
			name: "duplicates - keeps card with more contexts",
			cards: []ReverseCard{
				{Expression: "break the ice", Meaning: "to initiate conversation", Contexts: []ReverseContext{{Context: "She broke the ice.", MaskedContext: "She ______ the ice."}}},
				{Expression: "break the ice", Meaning: "to initiate conversation", Contexts: []ReverseContext{}},
			},
			wantCount: 1,
			validate: func(t *testing.T, result []ReverseCard) {
				assert.Equal(t, 1, len(result[0].Contexts), "should keep card with more contexts")
			},
		},
		{
			name: "case insensitive dedup",
			cards: []ReverseCard{
				{Expression: "Break the Ice", Meaning: "to initiate conversation"},
				{Expression: "break the ice", Meaning: "to initiate conversation", Contexts: []ReverseContext{{Context: "She broke the ice.", MaskedContext: "She ______ the ice."}}},
			},
			wantCount: 1,
			validate: func(t *testing.T, result []ReverseCard) {
				assert.Equal(t, 1, len(result[0].Contexts), "should keep card with more contexts")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := deduplicateReverseCards(tt.cards)
			assert.Equal(t, tt.wantCount, len(result))
			if tt.validate != nil {
				tt.validate(t, result)
			}
		})
	}
}

func TestDeduplicateCards(t *testing.T) {
	tests := []struct {
		name      string
		cards     []Card
		wantCount int
		validate  func(t *testing.T, result []Card)
	}{
		{
			name:      "empty input",
			cards:     []Card{},
			wantCount: 0,
		},
		{
			name: "no duplicates",
			cards: []Card{
				{Entry: "break the ice", Meaning: "to initiate conversation"},
				{Entry: "lose one's temper", Meaning: "to become very angry"},
			},
			wantCount: 2,
		},
		{
			name: "duplicates - keeps card with more examples",
			cards: []Card{
				{Entry: "break the ice", Meaning: "to initiate conversation", Examples: []Example{{Text: "She broke the ice.", Speaker: "Alice"}}},
				{Entry: "break the ice", Meaning: "to initiate conversation"},
			},
			wantCount: 1,
			validate: func(t *testing.T, result []Card) {
				assert.Equal(t, 1, len(result[0].Examples), "should keep card with more examples")
			},
		},
		{
			name: "case insensitive dedup",
			cards: []Card{
				{Entry: "Break the Ice", Meaning: "to initiate conversation"},
				{Entry: "break the ice", Meaning: "to initiate conversation", Examples: []Example{{Text: "She broke the ice.", Speaker: "Alice"}}},
			},
			wantCount: 1,
			validate: func(t *testing.T, result []Card) {
				assert.Equal(t, 1, len(result[0].Examples), "should keep card with more examples")
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			result := deduplicateCards(tt.cards)
			assert.Equal(t, tt.wantCount, len(result))
			if tt.validate != nil {
				tt.validate(t, result)
			}
		})
	}
}

func TestApplyForwardMask(t *testing.T) {
	// Two reverse-quiz cards whose contexts contain BOTH expressions. The
	// first card (index 0) shows its context to the user; that context must
	// hide the second card's expression too. The second card sees its own
	// context with only its own expression masked (since the first was
	// already revealed by then).
	cards := []ReverseCard{
		{
			Expression: "alpha",
			Contexts: []ReverseContext{
				{Context: "alpha and beta are friends.", MaskedContext: "alpha and beta are friends."},
			},
		},
		{
			Expression: "beta",
			Contexts: []ReverseContext{
				{Context: "alpha and beta are friends.", MaskedContext: "alpha and beta are friends."},
			},
		},
	}

	applyForwardMask(cards)

	assert.Equal(t, "______ and [...] are friends.", cards[0].Contexts[0].MaskedContext, "first card masks itself with ______ and future card with [...]")
	assert.Equal(t, "alpha and ______ are friends.", cards[1].Contexts[0].MaskedContext, "second card masks only itself; the previously-asked first card is visible")
}

// TestApplyForwardMask_SameAsMaskingEveryLaterCard pins that skipping the
// regexp for expressions absent from a context changes no output: the result
// equals masking every later card's expression, for different-case
// occurrences, Unicode case folding (the Kelvin sign folds to "k"), non-ASCII
// expressions, alt forms and words that merely contain a later answer.
func TestApplyForwardMask_SameAsMaskingEveryLaterCard(t *testing.T) {
	contexts := []string{
		"Break the ice, then GET ALONG; kick off, caf\u00e9 au lait, hanging out.",
		"\u212Aick off and speak, then a\u212Aick off.",
		"CAF\u00c9 AU LAIT and ran into a friend.",
	}
	expressions := []struct{ expression, alt string }{
		{"break the ice", ""}, {"get along", ""}, {"kick off", ""},
		{"caf\u00e9 au lait", ""}, {"hang out", ""}, {"speak", ""},
		{"run into", "ran into"}, {"friend", ""},
	}
	var cards []ReverseCard
	for i, e := range expressions {
		c := contexts[i%len(contexts)]
		cards = append(cards, ReverseCard{Expression: e.expression, AltForm: e.alt,
			Contexts: []ReverseContext{{Context: c, MaskedContext: c}}})
	}
	want := make([]string, len(cards))
	for i := range cards {
		ctx := maskOccurrences(cards[i].Contexts[0].MaskedContext, cards[i].Expression)
		if cards[i].AltForm != "" {
			ctx = maskOccurrences(ctx, cards[i].AltForm)
		}
		for k := i + 1; k < len(cards); k++ {
			ctx = maskOccurrencesAs(ctx, cards[k].Expression, "[...]")
			if cards[k].AltForm != "" {
				ctx = maskOccurrencesAs(ctx, cards[k].AltForm, "[...]")
			}
		}
		want[i] = ctx
	}

	applyForwardMask(cards)

	for i := range cards {
		assert.Equal(t, want[i], cards[i].Contexts[0].MaskedContext, "card %d", i)
	}
	assert.Equal(t, "______, then [...]; [...], [...], hanging out.", cards[0].Contexts[0].MaskedContext)
}

func TestApplyForwardMask_AltForm(t *testing.T) {
	// When a card has an inflected form (AltForm), both the primary expression
	// and the inflected form must be masked in future cards' contexts.
	cards := []ReverseCard{
		{
			Expression: "running",
			AltForm:    "run",
			Contexts:   []ReverseContext{{Context: "She is running fast.", MaskedContext: "She is running fast."}},
		},
		{
			Expression: "fast",
			Contexts:   []ReverseContext{{Context: "She likes to run fast.", MaskedContext: "She likes to run fast."}},
		},
	}

	applyForwardMask(cards)

	assert.Equal(t, "She is ______ [...].", cards[0].Contexts[0].MaskedContext, "first card masks itself with ______ and future card 'fast' with [...]")
	// Second card only masks itself; the past card's forms ('run', 'running') are now revealed.
	assert.Equal(t, "She likes to run ______.", cards[1].Contexts[0].MaskedContext, "second card masks only itself; the past card's forms are revealed")
}

func TestApplyForwardMask_PreservesHighlightMaskOfInflectedForm(t *testing.T) {
	// Regression: the answer's INFLECTED surface form ("went" for lemma "go") is
	// blanked only via the loader's highlight mask, stored in MaskedContext.
	// applyForwardMask must build ON TOP of MaskedContext so that mask survives —
	// rebuilding from the raw Context would mask only the bare lemma "go" (which
	// does not whole-word-match "went") and re-expose the answer. A later card's
	// expression in the same sentence must still be spoiler-masked as "[...]".
	cards := []ReverseCard{
		{
			Expression: "go",
			Contexts: []ReverseContext{{
				Context:       "She went home before the show.",
				MaskedContext: "She ______ home before the show.", // highlight "went" already blanked by the loader
			}},
		},
		{
			Expression: "show",
			Contexts:   []ReverseContext{{Context: "We watch the show.", MaskedContext: "We watch the show."}},
		},
	}

	applyForwardMask(cards)

	got := cards[0].Contexts[0].MaskedContext
	assert.NotContains(t, got, "went", "the inflected answer must stay blanked (highlight mask preserved)")
	assert.Contains(t, got, "______", "the answer blank is preserved")
	assert.Contains(t, got, "[...]", "a later card's expression is still spoiler-masked")
	assert.Equal(t, "She ______ home before the [...].", got)
}

func TestContainsExpressionWord(t *testing.T) {
	tests := []struct {
		name       string
		text       string
		expression string
		want       bool
	}{
		{
			name:       "exact match",
			text:       "happy",
			expression: "happy",
			want:       true,
		},
		{
			name:       "trivial inflection",
			text:       "happiness and joy",
			expression: "happy",
			want:       true,
		},
		{
			name:       "does not match words that merely appear in the expected meaning",
			text:       "feeling of great joy",
			expression: "happy",
			want:       false,
		},
		{
			name:       "does not match partial substring",
			text:       "of large size",
			expression: "huge",
			want:       false,
		},
		{
			name:       "case insensitive",
			text:       "Happy feelings",
			expression: "happy",
			want:       true,
		},
		{
			name:       "multi-word expression",
			text:       "she decided to break the ice at the party",
			expression: "break the ice",
			want:       true,
		},
		{
			name:       "expression starting with non-word character",
			text:       "she is the #1 fan of that band",
			expression: "#1 fan",
			want:       true,
		},
		{
			name:       "empty expression",
			text:       "anything",
			expression: "",
			want:       false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := containsExpressionWord(tt.text, tt.expression)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestMaskWord(t *testing.T) {
	tests := []struct {
		name       string
		context    string
		expression string
		definition string
		highlight  string
		want       string
	}{
		{
			name:       "simple word with surrounding spaces",
			context:    "the question is hard",
			expression: "question",
			want:       "the ______ is hard",
		},
		{
			name:       "case insensitive match",
			context:    "Question time",
			expression: "question",
			want:       "______ time",
		},
		{
			name:       "does not mask partial word",
			context:    "the questioning continues",
			expression: "question",
			want:       "the questioning continues",
		},
		{
			name:       "expression starting with non-word character",
			context:    "She is the #1 fan of that band.",
			expression: "#1 fan",
			want:       "She is the ______ of that band.",
		},
		{
			name:       "multiple consecutive occurrences",
			context:    "fast and fast and fast",
			expression: "fast",
			want:       "______ and ______ and ______",
		},
		{
			name:       "expression at end of context",
			context:    "an idiom for break the ice",
			expression: "break the ice",
			want:       "an idiom for ______",
		},
		{
			name:       "definition also masked",
			context:    "She used the term break the ice during the meeting",
			expression: "break ice",
			definition: "break the ice",
			want:       "She used the term ______ during the meeting",
		},
		{
			// Irregular inflection the lemma can't derive: lemma "go" never
			// substring-matches "went", so only the per-example highlight
			// masks it. Without this the reverse quiz would leak the answer.
			name:       "irregular highlight masked",
			context:    "She went home early yesterday.",
			expression: "go",
			highlight:  "went",
			want:       "She ______ home early yesterday.",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := maskWord(tt.context, tt.expression, tt.definition, tt.highlight)
			assert.Equal(t, tt.want, got)
		})
	}
}

// TestDefinitionsSectionSummaries_NaturalSessionOrdering pins the
// ordering rule that drove this helper's addition: session titles with
// a trailing integer ("Session 2", "Session 10") sort numerically, not
// lexically. Without this, the per-session list on the vocabulary quiz
// start page would put "Session 10" before "Session 2" — visible
// regression vs how etymology orders the same book.
//
// Per-section ReviewCount semantics are owned by definitionNoteKeys
// (notes without a history don't "need review" yet) and tested
// elsewhere; this test stays focused on ordering.
func TestDefinitionsSectionSummaries_NaturalSessionOrdering(t *testing.T) {
	defs := map[string]map[string][]notebook.Note{
		"Session 10": {"__index_0": {{Expression: "hesitate", Meaning: "to pause"}}},
		"Session 2":  {"__index_0": {{Expression: "stall", Meaning: "to delay"}}},
		"Intro":      {"__index_0": {{Expression: "warm up", Meaning: "to ease in"}}},
	}

	// Fallback case: no index order (nil), as for a standalone definitions
	// file loaded without an index.yml. Ordering falls back to
	// numeric-then-lexical.
	got := definitionsSectionSummaries(defs, nil, nil, false, nil)

	require.Len(t, got, 3)
	// Numbered sessions sort numerically before non-numbered ones; among
	// non-numbered, alphabetical. So: Session 2, Session 10, Intro.
	assert.Equal(t, "Session 2", got[0].Title)
	assert.Equal(t, "Session 10", got[1].Title)
	assert.Equal(t, "Intro", got[2].Title)
}

// TestDefinitionsSectionSummaries_IndexOrderPrimary pins the fix: when an
// index.yml order is supplied, sections come back in that declared order even
// when the titles carry no trailing integer (so the old numeric/lexical sort
// would scramble them). Titles NOT covered by the order fall back to the
// numeric/lexical sort and are appended after the index-ordered ones.
func TestDefinitionsSectionSummaries_IndexOrderPrimary(t *testing.T) {
	numberWords := []string{
		"ONE", "TWO", "THREE", "FOUR", "FIVE", "SIX", "SEVEN", "EIGHT",
		"NINE", "TEN", "ELEVEN", "TWELVE", "THIRTEEN", "FOURTEEN", "FIFTEEN",
	}
	defs := map[string]map[string][]notebook.Note{}
	order := make([]string, 0, len(numberWords))
	for i, w := range numberWords {
		title := "UNIT " + w
		order = append(order, title)
		defs[title] = map[string][]notebook.Note{
			"__index_0": {{Expression: "word" + strconv.Itoa(i), Meaning: "m" + strconv.Itoa(i)}},
		}
	}

	got := definitionsSectionSummaries(defs, order, nil, false, nil)

	require.Len(t, got, len(order))
	for i, title := range order {
		assert.Equalf(t, title, got[i].Title, "section %d must follow index order", i)
	}

	// Leftover titles not in the order are appended via the numeric/lexical
	// fallback, after every index-ordered section.
	defs["Appendix 10"] = map[string][]notebook.Note{"__index_0": {{Expression: "x", Meaning: "m"}}}
	defs["Appendix 2"] = map[string][]notebook.Note{"__index_0": {{Expression: "y", Meaning: "m"}}}

	got = definitionsSectionSummaries(defs, order, nil, false, nil)
	require.Len(t, got, len(order)+2)
	for i, title := range order {
		assert.Equal(t, title, got[i].Title)
	}
	// "Appendix 2" before "Appendix 10" (numeric), both after the index sections.
	assert.Equal(t, "Appendix 2", got[len(order)].Title)
	assert.Equal(t, "Appendix 10", got[len(order)+1].Title)
}

// TestService_DefinitionsBookSummaryMatchesLoad pins the contract that
// the vocab start-page badge count equals what the standard/reverse
// quiz actually loads for a definitions-only book.
//
// The mismatch this guards against: definitionNoteKeys used to skip
// the per-type SkippedAt gate that loadDefinitionCards /
// loadDefinitionReverseCards apply, so the badge over-counted any
// note the user had excluded from that quiz mode (and per-section
// counts diverged the same way via definitionsSectionSummaries).
//
// Per-direction cases — each fixture marks the single note skipped
// from that direction's quiz and asserts both directions agree with
// their loader.
func TestService_DefinitionsBookSummaryMatchesLoad(t *testing.T) {
	cases := []struct {
		name      string
		skippedAt string
	}{
		{
			name:      "notebook skip",
			skippedAt: `            notebook: "2025-01-20T10:00:00Z"` + "\n",
		},
		{
			name:      "reverse skip",
			skippedAt: `            reverse: "2025-01-20T10:00:00Z"` + "\n",
		},
		{
			name:      "no skip",
			skippedAt: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			defsDir, learningDir := makeDefinitionsBookSkipFixture(t, tc.skippedAt)

			svc := NewService(config.NotebooksConfig{
				DefinitionsDirectories: []string{defsDir},
				LearningNotesDirectory: learningDir,
			}, inference.StaticResolver(mock_inference.NewMockClient(ctrl)), make(map[string]rapidapi.Response),
				learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

			summaries, err := svc.LoadNotebookSummaries(0, true)
			require.NoError(t, err)
			var book *NotebookSummary
			for i := range summaries {
				if summaries[i].NotebookID == "skip-defs" {
					book = &summaries[i]
					break
				}
			}
			require.NotNil(t, book, "skip-defs must appear in summaries")
			require.Len(t, book.Sections, 1, "fixture has exactly one session")

			cards, err := svc.LoadCards(0, []string{"skip-defs"}, true, nil)
			require.NoError(t, err)
			assert.Equal(t, len(cards), book.ReviewCount,
				"notebook ReviewCount must equal len(LoadCards)")
			assert.Equal(t, len(cards), book.Sections[0].ReviewCount,
				"section ReviewCount must equal len(LoadCards)")

			reverseCards, err := svc.LoadReverseCards(0, []string{"skip-defs"}, false, true, nil)
			require.NoError(t, err)
			assert.Equal(t, len(reverseCards), book.ReverseReviewCount,
				"notebook ReverseReviewCount must equal len(LoadReverseCards)")
			assert.Equal(t, len(reverseCards), book.Sections[0].ReverseReviewCount,
				"section ReverseReviewCount must equal len(LoadReverseCards)")
		})
	}
}

// TestService_GradeNotebookAnswer_PassesStoredMeaningAsGroundTruth pins failure
// mode A at the request layer: the card's stored meaning MUST be sent to the
// judge as the authoritative ground truth, so the grader compares the learner's
// answer to the notebook's meaning instead of substituting its own dictionary
// definition. The stored meaning here is deliberately NARROWER than the word's
// common sense ("bank" = riverside land, not a financial institution) so a
// grader falling back to its own knowledge would score differently. GENERIC data.
func TestService_GradeNotebookAnswer_PassesStoredMeaningAsGroundTruth(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{
		Entry:   "bank",
		Meaning: "the land alongside a river",
	}

	var got inference.AnswerMeaningsRequest
	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).DoAndReturn(
		func(_ context.Context, req inference.AnswerMeaningsRequest) (inference.AnswerMeaningsResponse, error) {
			got = req
			return inference.AnswerMeaningsResponse{
				Answers: []inference.AnswerMeaning{{
					Expression:        req.Expressions[0].Expression,
					AnswersForContext: []inference.AnswersForContext{{Correct: true, Quality: 5}},
				}},
			}, nil
		})

	_, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "the ground next to a river", 1000)
	require.NoError(t, err)

	require.Len(t, got.Expressions, 1)
	assert.Equal(t, card.Meaning, got.Expressions[0].ReferenceMeaning,
		"the card's stored meaning must be sent to the judge as the authoritative ground truth")
	assert.Equal(t, "the ground next to a river", got.Expressions[0].Meaning,
		"the Meaning field carries the learner's answer, not the stored meaning")
}

// TestService_GradeNotebookAnswer_ExpectedAnswerIsStoredMeaningVerbatim pins the
// feedback half of failure mode A: when an answer is marked incorrect, the
// expected answer surfaced to the learner is the card's stored meaning VERBATIM,
// never a definition the model pulled from its own knowledge. Here the model
// returns its own canonical "meaning" field AND a terse reason; the learner-facing
// feedback must still carry the stored meaning and must not echo the model's
// invented definition. GENERIC data.
func TestService_GradeNotebookAnswer_ExpectedAnswerIsStoredMeaningVerbatim(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	svc := newTestService(t, mockClient)

	card := Card{
		Entry:   "bank",
		Meaning: "the land alongside a river",
	}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{{
				Expression: "bank",
				Meaning:    "a financial institution", // model's own definition — must never surface
				AnswersForContext: []inference.AnswersForContext{
					{Correct: false, Reason: "wrong sense", Quality: 1},
				},
			}},
		}, nil)

	result, err := svc.GradeNotebookAnswer(context.Background(), 0, card, "a place that holds money", 1000)
	require.NoError(t, err)
	assert.False(t, result.Correct)
	assert.Contains(t, result.Reason, card.Meaning,
		"incorrect feedback must surface the stored meaning verbatim as the expected answer")
	assert.NotContains(t, result.Reason, "a financial institution",
		"feedback must not echo a definition the model invented from its own knowledge")
}

// TestResolveByNotes pins that every note that gets no card carries an error
// code for its cause and a (logged) detail naming the word and why, while the other notes in the same call still
// resolve (one bad answer must never hide the others).
func TestResolveByNotes(t *testing.T) {
	type card struct{ id, notebook string }
	inBook := func(entry, senseID string, notebookIDs ...string) *notebook.NoteRecord {
		note := &notebook.NoteRecord{Entry: entry, SenseID: senseID}
		for _, id := range notebookIDs {
			note.NotebookNotes = append(note.NotebookNotes, notebook.NotebookNote{NotebookID: id})
		}
		return note
	}
	load := func(nbIDs []string) ([]card, error) {
		var cards []card
		for _, id := range nbIDs {
			if id == "broken" {
				return nil, fmt.Errorf("disk on fire")
			}
			cards = append(cards, card{"s-ice", id}, card{"s-temper", id})
		}
		return cards, nil
	}

	notes := []*notebook.NoteRecord{
		inBook("break the ice", "s-ice", "book"),
		inBook("orphan", "s-orphan"),
		inBook("no id", "", "book"),
		inBook("lose one's temper", "s-temper", "broken"),
		inBook("folded member", "s-member", "book"),
		inBook("lose one's temper", "s-temper", "book"),
		inBook("break the ice", "s-ice", "broken"),
	}
	cards, errs := resolveByNotes(notes, make([]string, len(notes)), load, func(c card) string { return c.id }, func(c card) string { return c.notebook })

	require.Len(t, errs, len(notes))
	assert.NoError(t, errs[0])
	assert.Equal(t, "s-ice", cards[0].id)
	assert.Equal(t, apperr.SaveNoNotebook, apperr.CodeOf(errs[1]))
	assert.EqualError(t, errs[1], `"orphan" is not in any notebook, so there is nowhere to save the answer`)
	assert.Equal(t, apperr.SaveNoSenseID, apperr.CodeOf(errs[2]))
	assert.EqualError(t, errs[2], `"no id" has no sense id, so its learning history cannot be found`)
	assert.Equal(t, apperr.SaveNotebookLoadFailed, apperr.CodeOf(errs[3]))
	assert.EqualError(t, errs[3], `could not load notebook broken to save "lose one's temper": disk on fire`)
	assert.Equal(t, apperr.SaveNotAQuizCard, apperr.CodeOf(errs[4]))
	assert.EqualError(t, errs[4], `"folded member" is not one of the quiz cards in notebook book (it may be grouped under another word, or no longer in the notebook)`)
	assert.NoError(t, errs[5])
	assert.Equal(t, "s-temper", cards[5].id)
	// The failed load is cached per notebook set, and so is its error: a second
	// note in that notebook reports the load failure, not a missing card.
	assert.Equal(t, apperr.SaveNotebookLoadFailed, apperr.CodeOf(errs[6]))
	assert.EqualError(t, errs[6], `could not load notebook broken to save "break the ice": disk on fire`)
}

// TestResolveByNotes_LoadsNotebooksTogether pins that a batch loads the cards
// of all its notes' notebooks in one load, and that a note whose card that
// load holds under another notebook (a word shared across notebooks) falls back
// to loading its own notebook, so it still resolves to the card it was quizzed
// from.
func TestResolveByNotes_LoadsNotebooksTogether(t *testing.T) {
	type card struct{ id, notebook string }
	var loads [][]string
	load := func(nbIDs []string) ([]card, error) {
		loads = append(loads, nbIDs)
		var cards []card
		seen := map[string]bool{}
		for _, id := range nbIDs {
			// The shared word is one card, under the first notebook loaded.
			for _, sense := range []string{"s-shared", "s-" + id} {
				if !seen[sense] {
					seen[sense] = true
					cards = append(cards, card{sense, id})
				}
			}
		}
		return cards, nil
	}
	note := func(senseID string, notebookIDs ...string) *notebook.NoteRecord {
		n := &notebook.NoteRecord{Entry: senseID, SenseID: senseID}
		for _, id := range notebookIDs {
			n.NotebookNotes = append(n.NotebookNotes, notebook.NotebookNote{NotebookID: id})
		}
		return n
	}
	notes := []*notebook.NoteRecord{
		note("s-a", "a"),
		note("s-b", "b"),
		note("s-shared", "a", "b"),
		note("s-shared", "a", "b"),
	}
	cards, errs := resolveByNotes(notes, []string{"", "", "a", "b"}, load,
		func(c card) string { return c.id }, func(c card) string { return c.notebook })

	for i, err := range errs {
		require.NoError(t, err, "note %d", i)
	}
	assert.Equal(t, card{"s-a", "a"}, cards[0])
	assert.Equal(t, card{"s-b", "b"}, cards[1])
	assert.Equal(t, card{"s-shared", "a"}, cards[2])
	assert.Equal(t, card{"s-shared", "b"}, cards[3])
	assert.Equal(t, [][]string{{"a", "b"}, {"b"}}, loads)
}
