package server

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"connectrpc.com/connect"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"

	apiv1 "github.com/at-ishikawa/langner/gen-protos/api/v1"
	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/dictionary/rapidapi"
	"github.com/at-ishikawa/langner/internal/inference"
	"github.com/at-ishikawa/langner/internal/learning"
	mock_inference "github.com/at-ishikawa/langner/internal/mocks/inference"
	mock_notebook "github.com/at-ishikawa/langner/internal/mocks/notebook"
	"github.com/at-ishikawa/langner/internal/notebook"
	"github.com/at-ishikawa/langner/internal/quiz"
)

func newTestHandler(t *testing.T, openaiClient inference.Client) *QuizHandler {
	t.Helper()

	storiesDir := t.TempDir()
	learningNotesDir := t.TempDir()

	svc := quiz.NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningNotesDir,
	}, inference.StaticResolver(openaiClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningNotesDir, nil), config.QuizConfig{})

	return NewQuizHandler(svc)
}

func newTestHandlerWithFixtures(t *testing.T, openaiClient inference.Client) (*QuizHandler, string) {
	t.Helper()

	storiesDir := t.TempDir()
	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()

	// Create story fixtures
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
	// Word must be answered in freeform first to be eligible for standard quiz.
	// Using "misunderstood" so the word doesn't count toward ReviewCount (which
	// requires hasAnyCorrectAnswer in addition to freeform-first).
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

	// Create flashcard fixtures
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
	// Word must be answered in freeform first to be eligible for standard quiz.
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "test-vocab.yml"), []byte(`- metadata:
    notebook_id: test-vocab
    title: "Basic Words"
    type: "flashcard"
  expressions:
    - expression: "serendipity"
      learned_logs:
        - status: "understood"
          learned_at: "2025-01-14"
          quiz_type: "freeform"
`), 0644))

	svc := quiz.NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(openaiClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})

	return NewQuizHandler(svc), learningDir
}

func TestQuizHandler_GetQuizOptions(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler := newTestHandler(t, mockClient)

	resp, err := handler.GetQuizOptions(
		context.Background(),
		connect.NewRequest(&apiv1.GetQuizOptionsRequest{}),
	)

	require.NoError(t, err)
	assert.NotNil(t, resp)
	assert.Empty(t, resp.Msg.GetNotebooks())
}

func TestQuizHandler_StartQuiz(t *testing.T) {
	tests := []struct {
		name        string
		notebookIDs []string
		wantCode    connect.Code
		wantErr     bool
	}{
		{
			name:        "returns INVALID_ARGUMENT when no notebook IDs provided",
			notebookIDs: nil,
			wantCode:    connect.CodeInvalidArgument,
			wantErr:     true,
		},
		{
			name:        "returns INVALID_ARGUMENT when empty notebook IDs slice",
			notebookIDs: []string{},
			wantCode:    connect.CodeInvalidArgument,
			wantErr:     true,
		},
		{
			name:        "returns NOT_FOUND for non-existent notebook",
			notebookIDs: []string{"non-existent"},
			wantCode:    connect.CodeNotFound,
			wantErr:     true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockClient := mock_inference.NewMockClient(ctrl)
			handler := newTestHandler(t, mockClient)

			resp, err := handler.StartQuiz(
				context.Background(),
				connect.NewRequest(&apiv1.StartQuizRequest{
					NotebookIds: tt.notebookIDs,
				}),
			)

			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, resp)
				connectErr, ok := err.(*connect.Error)
				require.True(t, ok)
				assert.Equal(t, tt.wantCode, connectErr.Code())
				return
			}

			require.NoError(t, err)
			assert.NotNil(t, resp)
		})
	}
}

func TestQuizHandler_GetQuizOptions_WithFixtures(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	resp, err := handler.GetQuizOptions(
		context.Background(),
		connect.NewRequest(&apiv1.GetQuizOptionsRequest{}),
	)

	require.NoError(t, err)
	require.NotNil(t, resp)

	notebooks := resp.Msg.GetNotebooks()
	assert.Len(t, notebooks, 2)

	summaryMap := make(map[string]*apiv1.NotebookSummary)
	for _, nb := range notebooks {
		summaryMap[nb.GetNotebookId()] = nb
	}

	storySummary := summaryMap["test-story"]
	require.NotNil(t, storySummary)
	assert.Equal(t, "Test Story", storySummary.GetName())
	// Only misunderstood answers in fixture → no words with correct answers → ReviewCount=0
	assert.Equal(t, int32(0), storySummary.GetReviewCount())

	vocabSummary := summaryMap["test-vocab"]
	require.NotNil(t, vocabSummary)
	assert.Equal(t, "Test Vocabulary", vocabSummary.GetName())
	assert.Equal(t, int32(1), vocabSummary.GetReviewCount())
}

func TestQuizHandler_StartQuiz_WithStoryNotebook(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	resp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-story"},
			IncludeUnstudied: true,
		}),
	)

	require.NoError(t, err)
	require.NotNil(t, resp)

	flashcards := resp.Msg.GetFlashcards()
	require.Len(t, flashcards, 1)
	assert.Equal(t, "preposterous", flashcards[0].GetEntry())
	assert.Greater(t, flashcards[0].GetNoteId(), int64(0))
	// buildFromConversations should find the conversation containing "preposterous"
	assert.NotEmpty(t, flashcards[0].GetExamples())
}

// A combined Standard + Reverse session starts the Reverse half with
// exclude_standard_due: a word the Standard half serves is not served again in
// Reverse, while the plain Reverse quiz still serves it.
func TestQuizHandler_StartReverseQuiz_ExcludeStandardDue(t *testing.T) {
	ctrl := gomock.NewController(t)
	handler, _ := newTestHandlerWithFixtures(t, mock_inference.NewMockClient(ctrl))
	ctx := context.Background()

	standard, err := handler.StartQuiz(ctx, connect.NewRequest(&apiv1.StartQuizRequest{
		NotebookIds: []string{"test-vocab"}, IncludeUnstudied: true,
	}))
	require.NoError(t, err)
	require.Len(t, standard.Msg.GetFlashcards(), 1)
	assert.Equal(t, "serendipity", standard.Msg.GetFlashcards()[0].GetEntry())

	plain, err := handler.StartReverseQuiz(ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{
		NotebookIds: []string{"test-vocab"}, IncludeUnstudied: true,
	}))
	require.NoError(t, err)
	assert.Len(t, plain.Msg.GetFlashcards(), 1, "the plain Reverse quiz still serves the word")

	combined, err := handler.StartReverseQuiz(ctx, connect.NewRequest(&apiv1.StartReverseQuizRequest{
		NotebookIds: []string{"test-vocab"}, IncludeUnstudied: true, ExcludeStandardDue: true,
	}))
	require.NoError(t, err)
	assert.Empty(t, combined.Msg.GetFlashcards(), "a word asked in Standard must not be asked in Reverse too")
}

func TestQuizHandler_StartReverseQuiz_ExcludeStandardDueRejectsMissingContext(t *testing.T) {
	ctrl := gomock.NewController(t)
	handler, _ := newTestHandlerWithFixtures(t, mock_inference.NewMockClient(ctrl))

	_, err := handler.StartReverseQuiz(context.Background(), connect.NewRequest(&apiv1.StartReverseQuizRequest{
		NotebookIds: []string{"test-vocab"}, ExcludeStandardDue: true, ListMissingContext: true,
	}))
	require.Error(t, err)
	assert.Equal(t, connect.CodeInvalidArgument, connect.CodeOf(err))
}

func TestQuizHandler_StartQuiz_WithNotebookSections(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	// Filter to a non-existent section so the result is empty even though
	// the notebook itself has matching content.
	resp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookSections: []*apiv1.NotebookSection{
				{NotebookId: "test-story", SectionTitles: []string{"Other Chapter"}},
			},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	assert.Empty(t, resp.Msg.GetFlashcards())

	// Filter to the actual chapter — the flashcard appears.
	resp, err = handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookSections: []*apiv1.NotebookSection{
				{NotebookId: "test-story", SectionTitles: []string{"Chapter One"}},
			},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	require.Len(t, resp.Msg.GetFlashcards(), 1)
	assert.Equal(t, "preposterous", resp.Msg.GetFlashcards()[0].GetEntry())
}

func TestQuizHandler_StartQuiz_RequiresNotebookSelection(t *testing.T) {
	ctrl := gomock.NewController(t)
	handler, _ := newTestHandlerWithFixtures(t, mock_inference.NewMockClient(ctrl))

	_, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{}),
	)
	require.Error(t, err)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInvalidArgument, connectErr.Code())
}

func TestQuizHandler_StartQuiz_WithFlashcardNotebook(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	resp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)

	require.NoError(t, err)
	require.NotNil(t, resp)

	flashcards := resp.Msg.GetFlashcards()
	require.Len(t, flashcards, 1)
	assert.Equal(t, "serendipity", flashcards[0].GetEntry())
	assert.Greater(t, flashcards[0].GetNoteId(), int64(0))
	require.Len(t, flashcards[0].GetExamples(), 1)
	assert.Equal(t, "It was pure serendipity that they met.", flashcards[0].GetExamples()[0].GetText())
}

func TestQuizHandler_StartQuiz_WithMultipleNotebooks(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	resp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-story", "test-vocab"},
			IncludeUnstudied: true,
		}),
	)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.Len(t, resp.Msg.GetFlashcards(), 2)
}

func TestQuizHandler_StartQuiz_WithDefinitionField(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)

	storiesDir := t.TempDir()
	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()

	// Create story with definition field set (covers expression = definition.Definition branch)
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
	// Word must be answered in freeform first to be eligible for standard quiz.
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

	// Create flashcard with definition field set
	vocabDir := filepath.Join(flashcardsDir, "test-vocab")
	require.NoError(t, os.MkdirAll(vocabDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "index.yml"), []byte(`id: test-vocab
name: Test Vocabulary
notebooks:
  - ./cards.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "cards.yml"), []byte(`- title: "Verb Forms"
  date: 2025-01-15T00:00:00Z
  cards:
    - expression: "go"
      definition: "went"
      meaning: "to move or travel"
      examples:
        - "She went to the store."
`), 0644))
	// Word must be answered in freeform first to be eligible for standard quiz.
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "test-vocab.yml"), []byte(`- metadata:
    notebook_id: test-vocab
    title: "Verb Forms"
    type: "flashcard"
  expressions:
    - expression: "go"
      learned_logs:
        - status: "misunderstood"
          learned_at: "2025-01-14"
          quiz_type: "freeform"
`), 0644))

	svc := quiz.NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	// Test story with definition field
	t.Run("story uses definition field as entry", func(t *testing.T) {
		resp, err := handler.StartQuiz(
			context.Background(),
			connect.NewRequest(&apiv1.StartQuizRequest{
				NotebookIds:      []string{"test-story"},
				IncludeUnstudied: true,
			}),
		)
		require.NoError(t, err)
		require.NotNil(t, resp)

		flashcards := resp.Msg.GetFlashcards()
		require.Len(t, flashcards, 1)
		assert.Equal(t, "ran", flashcards[0].GetEntry())
	})

	// Test flashcard with definition field
	t.Run("flashcard uses definition field as entry", func(t *testing.T) {
		resp, err := handler.StartQuiz(
			context.Background(),
			connect.NewRequest(&apiv1.StartQuizRequest{
				NotebookIds:      []string{"test-vocab"},
				IncludeUnstudied: true,
			}),
		)
		require.NoError(t, err)
		require.NotNil(t, resp)

		flashcards := resp.Msg.GetFlashcards()
		require.Len(t, flashcards, 1)
		assert.Equal(t, "went", flashcards[0].GetEntry())
	})
}

func TestQuizHandler_SubmitAnswer_UpdatesLearningHistory(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, learningDir := newTestHandlerWithFixtures(t, mockClient)

	// Start a quiz to populate the note store
	_, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)

	// Find the note ID for "serendipity"
	var noteID int64
	handler.mu.Lock()
	for id, note := range handler.noteStore {
		if note.Entry == "serendipity" {
			noteID = id
			break
		}
	}
	handler.mu.Unlock()
	require.Greater(t, noteID, int64(0))

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{
							Correct: true,
							Reason:  "The answer captures the core meaning.",
							Quality: 4,
						},
					},
				},
			},
		}, nil,
	)

	resp, err := handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         noteID,
			Answer:         "a fortunate discovery by accident",
			ResponseTimeMs: 1000,
		}),
	)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.True(t, resp.Msg.GetCorrect())
	assert.Equal(t, "a fortunate discovery by accident", resp.Msg.GetMeaning())

	// Verify learning history file was created
	historyPath := filepath.Join(learningDir, "test-vocab.yml")
	_, err = os.Stat(historyPath)
	assert.NoError(t, err)
}

// startQuizAndFindNote starts a quiz on the fixtures and returns the session
// note id for the given entry.
func startQuizAndFindNote(t *testing.T, handler *QuizHandler, notebookID, entry string) int64 {
	t.Helper()
	_, err := handler.StartQuiz(context.Background(), connect.NewRequest(&apiv1.StartQuizRequest{
		NotebookIds:      []string{notebookID},
		IncludeUnstudied: true,
	}))
	require.NoError(t, err)
	var noteID int64
	handler.mu.Lock()
	for id, note := range handler.noteStore {
		if note.Entry == entry {
			noteID = id
			break
		}
	}
	handler.mu.Unlock()
	require.Greater(t, noteID, int64(0))
	return noteID
}

// TestQuizHandler_SubmitAnswer_GradeErrorMapping proves the grade path surfaces
// actionable connect codes end to end (not a blanket Internal): a missing key
// resolves to FailedPrecondition and an upstream quota error to
// ResourceExhausted, via the shared mapGradeError.
func TestQuizHandler_SubmitAnswer_GradeErrorMapping(t *testing.T) {
	t.Run("no credential -> FailedPrecondition", func(t *testing.T) {
		// A nil client wraps to a resolver that returns inference.ErrNoCredential.
		handler, _ := newTestHandlerWithFixtures(t, nil)
		noteID := startQuizAndFindNote(t, handler, "test-vocab", "serendipity")

		_, err := handler.SubmitAnswer(context.Background(), connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId: noteID, Answer: "a fortunate discovery", ResponseTimeMs: 1000,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeFailedPrecondition, connect.CodeOf(err))
	})

	t.Run("quota provider error -> ResourceExhausted", func(t *testing.T) {
		ctrl := gomock.NewController(t)
		mockClient := mock_inference.NewMockClient(ctrl)
		handler, _ := newTestHandlerWithFixtures(t, mockClient)
		noteID := startQuizAndFindNote(t, handler, "test-vocab", "serendipity")

		mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
			inference.AnswerMeaningsResponse{},
			&inference.ProviderError{Provider: "openai", StatusCode: 429, Code: "insufficient_quota"},
		)

		_, err := handler.SubmitAnswer(context.Background(), connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId: noteID, Answer: "a fortunate discovery", ResponseTimeMs: 1000,
		}))
		require.Error(t, err)
		assert.Equal(t, connect.CodeResourceExhausted, connect.CodeOf(err))
	})
}

func TestQuizHandler_SubmitAnswer_UpdateLearningHistoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)

	learningDir := t.TempDir()

	svc := quiz.NewService(config.NotebooksConfig{
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	// Place a malformed YAML file in the learning directory to trigger error in SaveResult
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "test-notebook.yml"), []byte("{{invalid yaml"), 0644))

	// Manually populate the note store
	handler.noteStore[1] = quiz.Card{
		NotebookName: "test-notebook",
		StoryTitle:   "flashcards",
		Entry:        "comprehend",
		Meaning:      "to understand completely",
	}

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "comprehend",
					Meaning:    "to understand completely",
					AnswersForContext: []inference.AnswersForContext{
						{
							Correct: true,
							Reason:  "Good answer.",
							Quality: 4,
						},
					},
				},
			},
		}, nil,
	)

	resp, err := handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         1,
			Answer:         "to understand",
			ResponseTimeMs: 1000,
		}),
	)

	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInternal, connectErr.Code())
}

func TestQuizHandler_GetQuizOptions_LearningHistoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)

	learningDir := t.TempDir()

	svc := quiz.NewService(config.NotebooksConfig{
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	// Place a malformed YAML file in the learning directory
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "broken.yml"), []byte("{{invalid yaml"), 0644))

	resp, err := handler.GetQuizOptions(
		context.Background(),
		connect.NewRequest(&apiv1.GetQuizOptionsRequest{}),
	)

	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInternal, connectErr.Code())
}

func TestQuizHandler_GetQuizOptions_FilterError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)

	storiesDir := t.TempDir()
	learningDir := t.TempDir()

	// Create a story with an empty expression to trigger FilterStoryNotebooks error
	storyDir := filepath.Join(storiesDir, "bad-story")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: bad-story
name: Bad Story
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Chapter One"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "Opening"
      conversations:
        - speaker: "Alice"
          quote: "Hello there."
      definitions:
        - expression: ""
          meaning: "should fail validation"
`), 0644))

	svc := quiz.NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	resp, err := handler.GetQuizOptions(
		context.Background(),
		connect.NewRequest(&apiv1.GetQuizOptionsRequest{}),
	)

	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInternal, connectErr.Code())
}

func TestQuizHandler_StartQuiz_FilterFlashcardError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)

	flashcardsDir := t.TempDir()
	learningDir := t.TempDir()

	// Create a flashcard with an empty expression to trigger FilterFlashcardNotebooks error
	vocabDir := filepath.Join(flashcardsDir, "bad-vocab")
	require.NoError(t, os.MkdirAll(vocabDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "index.yml"), []byte(`id: bad-vocab
name: Bad Vocabulary
notebooks:
  - ./cards.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(vocabDir, "cards.yml"), []byte(`- title: "Bad Cards"
  date: 2025-01-15T00:00:00Z
  cards:
    - expression: ""
      meaning: "should fail validation"
`), 0644))

	svc := quiz.NewService(config.NotebooksConfig{
		FlashcardsDirectories:  []string{flashcardsDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	resp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"bad-vocab"},
			IncludeUnstudied: true,
		}),
	)

	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInternal, connectErr.Code())
}

func TestQuizHandler_StartQuiz_FilterStoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)

	storiesDir := t.TempDir()
	learningDir := t.TempDir()

	// Create a story with an empty expression to trigger FilterStoryNotebooks error in loadStoryCards
	storyDir := filepath.Join(storiesDir, "bad-story")
	require.NoError(t, os.MkdirAll(storyDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "index.yml"), []byte(`id: bad-story
name: Bad Story
notebooks:
  - ./episodes.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(storyDir, "episodes.yml"), []byte(`- event: "Chapter One"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "Opening"
      conversations:
        - speaker: "Alice"
          quote: "Hello there."
      definitions:
        - expression: ""
          meaning: "should fail validation"
`), 0644))

	svc := quiz.NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	resp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"bad-story"},
			IncludeUnstudied: true,
		}),
	)

	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInternal, connectErr.Code())
}

func TestQuizHandler_StartQuiz_LearningHistoryError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)

	storiesDir := t.TempDir()
	learningDir := t.TempDir()

	// Create a valid story directory so the notebook is found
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
          quote: "Hello there."
      definitions:
        - expression: "hello"
          meaning: "a greeting"
`), 0644))

	svc := quiz.NewService(config.NotebooksConfig{
		StoriesDirectories:     []string{storiesDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	// Place a malformed YAML file in the learning directory
	require.NoError(t, os.WriteFile(filepath.Join(learningDir, "broken.yml"), []byte("{{invalid yaml"), 0644))

	resp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-story"},
			IncludeUnstudied: true,
		}),
	)

	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInternal, connectErr.Code())
}

func TestQuizHandler_SubmitAnswer(t *testing.T) {
	tests := []struct {
		name           string
		noteID         int64
		answer         string
		setupNoteStore func(h *QuizHandler)
		setupMock      func(m *mock_inference.MockClient)
		wantCode       connect.Code
		wantErr        bool
		wantCorrect    bool
		wantMeaning    string
		wantReason     string
	}{
		{
			name:     "returns INVALID_ARGUMENT when note_id is zero",
			noteID:   0,
			answer:   "some answer",
			wantCode: connect.CodeInvalidArgument,
			wantErr:  true,
		},
		// The min_len:1 / pattern:"\\S" constraint on `answer` was removed
		// when is_skipped was added: an empty answer is now legitimate when
		// is_skipped=true (the backend records the answer as incorrect
		// without grading). The empty-answer rejection assertions that
		// used to live here are obsolete.
		{
			name:     "returns NOT_FOUND when note does not exist in session",
			noteID:   999,
			answer:   "some answer",
			wantCode: connect.CodeNotFound,
			wantErr:  true,
		},
		{
			name:   "returns correct result for correct answer",
			noteID: 1,
			answer: "to understand",
			setupNoteStore: func(h *QuizHandler) {
				h.noteStore[1] = quiz.Card{
					NotebookName: "test-notebook",
					StoryTitle:   "flashcards",
					Entry:        "comprehend",
					Meaning:      "to understand completely",
				}
			},
			setupMock: func(m *mock_inference.MockClient) {
				m.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
					inference.AnswerMeaningsResponse{
						Answers: []inference.AnswerMeaning{
							{
								Expression: "comprehend",
								Meaning:    "to understand completely",
								AnswersForContext: []inference.AnswersForContext{
									{
										Correct: true,
										Reason:  "The answer captures the core meaning.",
										Quality: 4,
									},
								},
							},
						},
					}, nil,
				)
			},
			wantCorrect: true,
			wantMeaning: "to understand completely",
			wantReason:  "The answer captures the core meaning.",
		},
		{
			name:   "returns incorrect result for wrong answer",
			noteID: 1,
			answer: "to eat",
			setupNoteStore: func(h *QuizHandler) {
				h.noteStore[1] = quiz.Card{
					NotebookName: "test-notebook",
					StoryTitle:   "flashcards",
					Entry:        "comprehend",
					Meaning:      "to understand completely",
				}
			},
			setupMock: func(m *mock_inference.MockClient) {
				m.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
					inference.AnswerMeaningsResponse{
						Answers: []inference.AnswerMeaning{
							{
								Expression: "comprehend",
								Meaning:    "to understand completely",
								AnswersForContext: []inference.AnswersForContext{
									{
										Correct: false,
										Reason:  "The answer does not match the meaning.",
										Quality: 1,
									},
								},
							},
						},
					}, nil,
				)
			},
			wantCorrect: false,
			wantMeaning: "to understand completely",
			// The model's reason is kept and the expected answer is appended so
			// an incorrect verdict always tells the learner what to say.
			wantReason: `The answer does not match the meaning. Expected answer: "to understand completely".`,
		},
		{
			name:   "returns INTERNAL when inference fails",
			noteID: 1,
			answer: "some answer",
			setupNoteStore: func(h *QuizHandler) {
				h.noteStore[1] = quiz.Card{
					NotebookName: "test-notebook",
					StoryTitle:   "flashcards",
					Entry:        "comprehend",
					Meaning:      "to understand completely",
				}
			},
			setupMock: func(m *mock_inference.MockClient) {
				m.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
					inference.AnswerMeaningsResponse{}, assert.AnError,
				)
			},
			wantCode: connect.CodeInternal,
			wantErr:  true,
		},
		{
			name:   "returns INTERNAL when inference returns empty answers",
			noteID: 1,
			answer: "some answer",
			setupNoteStore: func(h *QuizHandler) {
				h.noteStore[1] = quiz.Card{
					NotebookName: "test-notebook",
					StoryTitle:   "flashcards",
					Entry:        "comprehend",
					Meaning:      "to understand completely",
				}
			},
			setupMock: func(m *mock_inference.MockClient) {
				m.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
					inference.AnswerMeaningsResponse{Answers: nil}, nil,
				)
			},
			wantCode: connect.CodeInternal,
			wantErr:  true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockClient := mock_inference.NewMockClient(ctrl)
			handler := newTestHandler(t, mockClient)

			if tt.setupNoteStore != nil {
				tt.setupNoteStore(handler)
			}
			if tt.setupMock != nil {
				tt.setupMock(mockClient)
			}

			resp, err := handler.SubmitAnswer(
				context.Background(),
				connect.NewRequest(&apiv1.SubmitAnswerRequest{
					NoteId:         tt.noteID,
					Answer:         tt.answer,
					ResponseTimeMs: 1000,
				}),
			)

			if tt.wantErr {
				require.Error(t, err)
				assert.Nil(t, resp)
				connectErr, ok := err.(*connect.Error)
				require.True(t, ok)
				assert.Equal(t, tt.wantCode, connectErr.Code())
				return
			}

			require.NoError(t, err)
			require.NotNil(t, resp)
			assert.Equal(t, tt.wantCorrect, resp.Msg.GetCorrect())
			assert.Equal(t, tt.wantMeaning, resp.Msg.GetMeaning())
			assert.Equal(t, tt.wantReason, resp.Msg.GetReason())
		})
	}
}

// TestQuizHandler_SubmitAnswer_Skip verifies the is_skipped contract: when
// the client sets IsSkipped=true the backend records the answer as incorrect
// without calling the inference client. Regression for the bug where the
// frontend sent "I don't know" as a sentinel string and the LLM occasionally
// graded that as Correct=true (e.g. for "inoculate").
func TestQuizHandler_SubmitAnswer_Skip(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	// No AnswerMeanings expectation: the skip path must bypass the LLM.
	handler := newTestHandler(t, mockClient)
	handler.noteStore[1] = quiz.Card{
		NotebookName: "test-notebook",
		StoryTitle:   "flashcards",
		Entry:        "comprehend",
		Meaning:      "to understand completely",
	}

	resp, err := handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         1,
			Answer:         "",
			IsSkipped:      true,
			ResponseTimeMs: 1000,
		}),
	)

	require.NoError(t, err)
	require.NotNil(t, resp)
	assert.False(t, resp.Msg.GetCorrect(), "skipped answer must be recorded as incorrect")
	assert.Equal(t, "skipped by user", resp.Msg.GetReason())
	assert.Equal(t, "to understand completely", resp.Msg.GetMeaning())
}

// TestQuizHandler_SubmitAnswer_WordDetail exercises the full RPC pipeline
// (YAML fixture → StartQuiz → SubmitAnswer) and verifies that WordDetail
// fields (origin, origin_parts, synonyms, antonyms, memo, pronunciation,
// part_of_speech) are correctly populated in the response across all
// notebook types and data patterns.
func TestQuizHandler_SubmitAnswer_WordDetail(t *testing.T) {
	type wantWordDetail struct {
		origin        string
		pronunciation string
		partOfSpeech  string
		synonyms      []string
		antonyms      []string
		memo          string
		originParts   []*apiv1.WordOriginPart
		nilDetail     bool // expect response.WordDetail to be nil (when all fields empty)
	}

	tests := []struct {
		name         string
		notebookType string // "story" or "flashcard"
		expression   string
		// notebookYAML is the content of the story/flashcard notebook file.
		notebookYAML string
		want         wantWordDetail
	}{
		{
			name:         "story word with origin prose only (e.g. idiom)",
			notebookType: "story",
			expression:   "break the ice",
			notebookYAML: `- event: "Ep 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "S1"
      conversations:
        - speaker: "Alice"
          quote: "Let me break the ice."
      definitions:
        - expression: "break the ice"
          meaning: "initiate conversation"
          origin: "Refers to ships breaking winter ice to sail."
`,
			want: wantWordDetail{
				origin: "Refers to ships breaking winter ice to sail.",
			},
		},
		{
			name:         "story word with pronunciation and part_of_speech",
			notebookType: "story",
			expression:   "rejoice",
			notebookYAML: `- event: "Ep 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "S1"
      conversations:
        - speaker: "Alice"
          quote: "I rejoice at the news."
      definitions:
        - expression: "rejoice"
          meaning: "to feel joy"
          part_of_speech: "verb"
          pronunciation: "/rɪˈdʒɔɪs/"
`,
			want: wantWordDetail{
				pronunciation: "/rɪˈdʒɔɪs/",
				partOfSpeech:  "verb",
			},
		},
		{
			name:         "story word with synonyms and antonyms",
			notebookType: "story",
			expression:   "happy",
			notebookYAML: `- event: "Ep 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "S1"
      conversations:
        - speaker: "Alice"
          quote: "She feels happy."
      definitions:
        - expression: "happy"
          meaning: "feeling joy"
          synonyms: [joyful, pleased]
          antonyms: [sad, unhappy]
`,
			want: wantWordDetail{
				synonyms: []string{"joyful", "pleased"},
				antonyms: []string{"sad", "unhappy"},
			},
		},
		{
			name:         "story word with memo",
			notebookType: "story",
			expression:   "turf war",
			notebookYAML: `- event: "Ep 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "S1"
      conversations:
        - speaker: "Alice"
          quote: "This is a turf war."
      definitions:
        - expression: "turf war"
          meaning: "a struggle for control"
          memo: "Also used for street gang territory disputes."
`,
			want: wantWordDetail{
				memo: "Also used for street gang territory disputes.",
			},
		},
		{
			name:         "story word with all fields populated",
			notebookType: "story",
			expression:   "commence",
			notebookYAML: `- event: "Ep 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "S1"
      conversations:
        - speaker: "Alice"
          quote: "Let us commence the meeting."
      definitions:
        - expression: "commence"
          meaning: "to begin"
          part_of_speech: "verb"
          pronunciation: "/kəˈmɛns/"
          origin: "From Latin cominitiare."
          synonyms: [begin, start]
          antonyms: [end, finish]
          memo: "Formal register."
`,
			want: wantWordDetail{
				origin:        "From Latin cominitiare.",
				pronunciation: "/kəˈmɛns/",
				partOfSpeech:  "verb",
				synonyms:      []string{"begin", "start"},
				antonyms:      []string{"end", "finish"},
				memo:          "Formal register.",
			},
		},
		{
			name:         "story word with no WordDetail fields produces nil detail",
			notebookType: "story",
			expression:   "simple",
			notebookYAML: `- event: "Ep 1"
  date: 2025-01-15T00:00:00Z
  scenes:
    - scene: "S1"
      conversations:
        - speaker: "Alice"
          quote: "A simple case."
      definitions:
        - expression: "simple"
          meaning: "not complicated"
`,
			want: wantWordDetail{nilDetail: true},
		},
		{
			name:         "flashcard with origin and synonyms",
			notebookType: "flashcard",
			expression:   "serendipity",
			notebookYAML: `- title: "Basic"
  date: 2025-01-15T00:00:00Z
  cards:
    - expression: "serendipity"
      meaning: "a fortunate discovery"
      origin: "Coined by Horace Walpole in 1754."
      synonyms: [chance, fortune]
`,
			want: wantWordDetail{
				origin:   "Coined by Horace Walpole in 1754.",
				synonyms: []string{"chance", "fortune"},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			ctrl := gomock.NewController(t)
			mockClient := mock_inference.NewMockClient(ctrl)

			storiesDir := t.TempDir()
			flashcardsDir := t.TempDir()
			learningDir := t.TempDir()

			const notebookID = "wd-test"
			const eventTitle = "Ep 1"
			const sceneTitle = "S1"
			const flashcardTitle = "Basic"

			switch tt.notebookType {
			case "story":
				nbDir := filepath.Join(storiesDir, notebookID)
				require.NoError(t, os.MkdirAll(nbDir, 0755))
				require.NoError(t, os.WriteFile(filepath.Join(nbDir, "index.yml"), []byte(
					"id: "+notebookID+"\nname: Test\nnotebooks:\n  - ./episodes.yml\n",
				), 0644))
				require.NoError(t, os.WriteFile(filepath.Join(nbDir, "episodes.yml"), []byte(tt.notebookYAML), 0644))
				// Learning history: freeform-first with a correct answer so the
				// word is eligible for standard quiz.
				require.NoError(t, os.WriteFile(filepath.Join(learningDir, notebookID+".yml"), []byte(
					"- metadata:\n    notebook_id: "+notebookID+"\n    title: \""+eventTitle+"\"\n  scenes:\n    - metadata:\n        title: \""+sceneTitle+"\"\n      expressions:\n        - expression: \""+tt.expression+"\"\n          learned_logs:\n            - status: \"usable\"\n              learned_at: \"2025-01-14\"\n              quiz_type: \"freeform\"\n",
				), 0644))

			case "flashcard":
				nbDir := filepath.Join(flashcardsDir, notebookID)
				require.NoError(t, os.MkdirAll(nbDir, 0755))
				require.NoError(t, os.WriteFile(filepath.Join(nbDir, "index.yml"), []byte(
					"id: "+notebookID+"\nname: Test\nnotebooks:\n  - ./cards.yml\n",
				), 0644))
				require.NoError(t, os.WriteFile(filepath.Join(nbDir, "cards.yml"), []byte(tt.notebookYAML), 0644))
				require.NoError(t, os.WriteFile(filepath.Join(learningDir, notebookID+".yml"), []byte(
					"- metadata:\n    notebook_id: "+notebookID+"\n    title: \""+flashcardTitle+"\"\n    type: \"flashcard\"\n  expressions:\n    - expression: \""+tt.expression+"\"\n      learned_logs:\n        - status: \"usable\"\n          learned_at: \"2025-01-14\"\n          quiz_type: \"freeform\"\n",
				), 0644))
			}

			svc := quiz.NewService(config.NotebooksConfig{
				StoriesDirectories:     []string{storiesDir},
				FlashcardsDirectories:  []string{flashcardsDir},
				LearningNotesDirectory: learningDir,
			}, inference.StaticResolver(mockClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
			handler := NewQuizHandler(svc)

			// Start the quiz to populate the note store
			startResp, err := handler.StartQuiz(context.Background(), connect.NewRequest(&apiv1.StartQuizRequest{
				NotebookIds:      []string{notebookID},
				IncludeUnstudied: true,
			}))
			require.NoError(t, err)
			require.NotEmpty(t, startResp.Msg.GetFlashcards(), "quiz should have at least one card")

			// Find the card matching the expression
			var noteID int64
			for _, fc := range startResp.Msg.GetFlashcards() {
				if fc.GetEntry() == tt.expression {
					noteID = fc.GetNoteId()
					break
				}
			}
			require.NotZero(t, noteID, "expression %q should be in the quiz", tt.expression)

			// Mock inference
			mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
				inference.AnswerMeaningsResponse{
					Answers: []inference.AnswerMeaning{{
						Expression: tt.expression,
						AnswersForContext: []inference.AnswersForContext{{
							Correct: true, Reason: "match", Quality: 4,
						}},
					}},
				}, nil,
			)

			// Submit the answer
			resp, err := handler.SubmitAnswer(context.Background(), connect.NewRequest(&apiv1.SubmitAnswerRequest{
				NoteId:         noteID,
				Answer:         "any answer",
				ResponseTimeMs: 1000,
			}))
			require.NoError(t, err)
			require.NotNil(t, resp)

			wd := resp.Msg.GetWordDetail()
			if tt.want.nilDetail {
				assert.Nil(t, wd, "expected WordDetail to be nil when all fields empty")
				return
			}
			require.NotNil(t, wd, "expected WordDetail to be populated")

			assert.Equal(t, tt.want.origin, wd.GetOrigin(), "origin")
			assert.Equal(t, tt.want.pronunciation, wd.GetPronunciation(), "pronunciation")
			assert.Equal(t, tt.want.partOfSpeech, wd.GetPartOfSpeech(), "part_of_speech")
			assert.Equal(t, tt.want.memo, wd.GetMemo(), "memo")
			if len(tt.want.synonyms) == 0 {
				assert.Empty(t, wd.GetSynonyms(), "synonyms")
			} else {
				assert.Equal(t, tt.want.synonyms, wd.GetSynonyms(), "synonyms")
			}
			if len(tt.want.antonyms) == 0 {
				assert.Empty(t, wd.GetAntonyms(), "antonyms")
			} else {
				assert.Equal(t, tt.want.antonyms, wd.GetAntonyms(), "antonyms")
			}
		})
	}
}

func TestValidateRequest(t *testing.T) {
	tests := []struct {
		name          string
		msg           proto.Message
		wantErr       bool
		wantDetailLen int
	}{
		{
			name:    "valid StartQuizRequest passes",
			msg:     &apiv1.StartQuizRequest{NotebookIds: []string{"nb-1"}},
			wantErr: false,
		},
		// Empty notebook_ids is now caught by resolveNotebookSections in
		// each Start* handler (the proto-level min_items rule was removed
		// to allow notebook_sections as an alternative). See
		// TestQuizHandler_StartQuiz_RequiresNotebookSelection.
		{
			name:    "valid SubmitAnswerRequest passes",
			msg:     &apiv1.SubmitAnswerRequest{NoteId: 1, Answer: "hello"},
			wantErr: false,
		},
		{
			name:          "zero note_id returns error with detail",
			msg:           &apiv1.SubmitAnswerRequest{NoteId: 0, Answer: "hello"},
			wantErr:       true,
			wantDetailLen: 1,
		},
		// Empty / whitespace answers used to be rejected at validate time;
		// the constraint was removed alongside is_skipped (skipping always
		// sends an empty answer). Only the note_id rule remains.
		{
			name:          "multiple violations returns error with detail",
			msg:           &apiv1.SubmitAnswerRequest{NoteId: 0, Answer: "hello"},
			wantErr:       true,
			wantDetailLen: 1,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := validateRequest(tt.msg)
			if !tt.wantErr {
				assert.Nil(t, got)
				return
			}
			require.NotNil(t, got)
			assert.Equal(t, connect.CodeInvalidArgument, got.Code())
			assert.Len(t, got.Details(), tt.wantDetailLen)
		})
	}
}

func TestQuizHandler_GetQuizOptions_BooksHaveKind(t *testing.T) {
	booksDir := t.TempDir()
	learningDir := t.TempDir()

	// Create a book without a "kind" field in index.yml (as epub-imported books look)
	bookDir := filepath.Join(booksDir, "test-book")
	require.NoError(t, os.MkdirAll(bookDir, 0755))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "index.yml"), []byte(`id: test-book
name: Test Book
notebooks:
  - 001-chapter-1.yml
`), 0644))
	require.NoError(t, os.WriteFile(filepath.Join(bookDir, "001-chapter-1.yml"), []byte(`- event: "Chapter 1"
  date: 2024-01-01T00:00:00Z
  scenes:
    - scene: ""
      statements:
        - "It was a bright cold day in April."
`), 0644))

	ctrl := gomock.NewController(t)
	defer ctrl.Finish()
	openaiClient := mock_inference.NewMockClient(ctrl)

	svc := quiz.NewService(config.NotebooksConfig{
		BooksDirectories:       []string{booksDir},
		LearningNotesDirectory: learningDir,
	}, inference.StaticResolver(openaiClient), make(map[string]rapidapi.Response), learning.NewYAMLLearningRepository(learningDir, nil), config.QuizConfig{})
	handler := NewQuizHandler(svc)

	resp, err := handler.GetQuizOptions(
		context.Background(),
		connect.NewRequest(&apiv1.GetQuizOptionsRequest{}),
	)

	require.NoError(t, err)
	require.NotNil(t, resp)

	var book *apiv1.NotebookSummary
	for _, n := range resp.Msg.GetNotebooks() {
		if n.GetNotebookId() == "test-book" {
			book = n
			break
		}
	}

	require.NotNil(t, book, "book should appear in GetQuizOptions response")
	assert.Equal(t, "Books", book.GetKind(), "book kind should be 'Books'")
}

func TestQuizHandler_SkipWord_FromSession(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, learningDir := newTestHandlerWithFixtures(t, mockClient)

	// Start a quiz to populate the note store
	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	require.Len(t, startResp.Msg.GetFlashcards(), 1)

	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	// First submit an answer so there's a learning history entry
	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "Good.", Quality: 4},
					},
				},
			},
		}, nil,
	)
	_, err = handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         noteID,
			Answer:         "a fortunate discovery by accident",
			ResponseTimeMs: 1000,
		}),
	)
	require.NoError(t, err)

	// Now skip the word
	resp, err := handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId:    noteID,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
		}),
	)
	require.NoError(t, err)
	assert.NotNil(t, resp)

	// Verify learning history file was updated
	historyPath := filepath.Join(learningDir, "test-vocab.yml")
	_, err = os.Stat(historyPath)
	assert.NoError(t, err)
}

func TestQuizHandler_SkipWord_ValidationError(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler := newTestHandler(t, mockClient)

	resp, err := handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId:    0,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
		}),
	)
	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeInvalidArgument, connectErr.Code())
}

func TestQuizHandler_SkipWord_NotFound(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler := newTestHandler(t, mockClient)

	resp, err := handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId:    999,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
		}),
	)
	require.Error(t, err)
	assert.Nil(t, resp)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())
}

// TestQuizHandler_SkipWord_BatchPersistsAllTypes pins the batched SkipWord
// API. The "All" toggle on the notebook detail page sends every quiz mode
// in one request; the previous per-type RPC raced when the UI fanned the
// calls out concurrently and dropped some of the skips. With the batched
// shape, a single read-modify-write applies them atomically.
func TestQuizHandler_SkipWord_BatchPersistsAllTypes(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, learningDir := newTestHandlerWithFixtures(t, mockClient)

	// Start a quiz so the in-memory note store has a noteID we can call SkipWord with.
	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	_, err = handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId: noteID,
			QuizTypes: []apiv1.QuizType{
				apiv1.QuizType_QUIZ_TYPE_STANDARD,
				apiv1.QuizType_QUIZ_TYPE_REVERSE,
				apiv1.QuizType_QUIZ_TYPE_FREEFORM,
			},
		}),
	)
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(learningDir, "test-vocab.yml"))
	require.NoError(t, err)
	var got []notebook.LearningHistory
	require.NoError(t, yaml.Unmarshal(raw, &got))
	require.Len(t, got, 1)
	require.Len(t, got[0].Expressions, 1)

	skipped := got[0].Expressions[0].SkippedAt
	assert.Contains(t, skipped, "notebook", "standard skip must persist")
	assert.Contains(t, skipped, "reverse", "reverse skip must persist")
	assert.Contains(t, skipped, "freeform", "freeform skip must persist")
}

// TestQuizHandler_ResumeWord_BatchClearsAllTypes mirrors the SkipWord batch
// test for the resume side: a single request must clear every listed
// quiz-type slot in one read-modify-write.
func TestQuizHandler_ResumeWord_BatchClearsAllTypes(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, learningDir := newTestHandlerWithFixtures(t, mockClient)

	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	allTypes := []apiv1.QuizType{
		apiv1.QuizType_QUIZ_TYPE_STANDARD,
		apiv1.QuizType_QUIZ_TYPE_REVERSE,
		apiv1.QuizType_QUIZ_TYPE_FREEFORM,
	}
	_, err = handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{NoteId: noteID, QuizTypes: allTypes}),
	)
	require.NoError(t, err)

	_, err = handler.ResumeWord(
		context.Background(),
		connect.NewRequest(&apiv1.ResumeWordRequest{NoteId: noteID, QuizTypes: allTypes}),
	)
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(learningDir, "test-vocab.yml"))
	require.NoError(t, err)
	var got []notebook.LearningHistory
	require.NoError(t, yaml.Unmarshal(raw, &got))
	require.Len(t, got, 1)
	require.Len(t, got[0].Expressions, 1)
	assert.Empty(t, got[0].Expressions[0].SkippedAt, "every listed slot should be cleared")
}

// SkipWord must succeed when called from outside an active quiz session
// (e.g. the notebook detail page's per-type skip checkboxes), as long as
// the note repository is wired. Without SetNoteRepository wiring in
// main.go, resolveCardInfo falls through to "no database configured"
// even though the DB is available — exactly the bug that 18:24 produced.
func TestQuizHandler_SkipWord_FromNotebookDetailPage(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	const noteID int64 = 3450014

	// First call without noteRepository wired — emulates the bug.
	_, err := handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId:    noteID,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
		}),
	)
	require.Error(t, err)
	connectErr, ok := err.(*connect.Error)
	require.True(t, ok)
	assert.Equal(t, connect.CodeNotFound, connectErr.Code())
	assert.Equal(t, "Couldn't exclude this word. (Error ACT-102)", connectErr.Message())

	// Now wire the repository (what main.go must do) and retry.
	mockRepo := mock_notebook.NewMockNoteRepository(ctrl)
	handler.SetNoteRepository(mockRepo)
	mockRepo.EXPECT().FindByID(gomock.Any(), noteID).Return(&notebook.NoteRecord{
		ID:    noteID,
		Usage: "egoist",
		Entry: "egoist",
		NotebookNotes: []notebook.NotebookNote{
			{NotebookID: "word-power-made-easy", Group: "Roots", Subgroup: "ego (self)"},
		},
	}, nil)

	_, err = handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId:    noteID,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
		}),
	)
	require.NoError(t, err)
}

func TestQuizHandler_ResumeWord_FromSession(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	// Start a quiz to populate the note store
	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	// Submit an answer first
	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "Good.", Quality: 4},
					},
				},
			},
		}, nil,
	)
	_, err = handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         noteID,
			Answer:         "a fortunate discovery by accident",
			ResponseTimeMs: 1000,
		}),
	)
	require.NoError(t, err)

	// Skip the word first
	_, err = handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId:    noteID,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
		}),
	)
	require.NoError(t, err)

	// Now resume it
	resp, err := handler.ResumeWord(
		context.Background(),
		connect.NewRequest(&apiv1.ResumeWordRequest{
			NoteId:    noteID,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
		}),
	)
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

func TestQuizHandler_OverrideAnswer_FromSession(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	// Start a quiz to populate the note store
	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	// Submit a correct answer
	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "Good.", Quality: 4},
					},
				},
			},
		}, nil,
	)
	submitResp, err := handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         noteID,
			Answer:         "a fortunate discovery by accident",
			ResponseTimeMs: 1000,
		}),
	)
	require.NoError(t, err)
	learnedAt := submitResp.Msg.GetLearnedAt()
	require.NotEmpty(t, learnedAt)
	markIncorrect := false

	// Override the answer (correct -> incorrect)
	resp, err := handler.OverrideAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.OverrideAnswerRequest{
			NoteId: noteID, LearnedAt: learnedAt, MarkCorrect: &markIncorrect,
		}),
	)
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Msg.GetNextReviewDate(), "a saved override reports its new review date")
	assert.Equal(t, "understood", resp.Msg.GetOriginalStatus())

	// Nothing to change is an error the learner sees, never an empty success.
	tests := []struct {
		name     string
		req      *apiv1.OverrideAnswerRequest
		wantCode connect.Code
		wantMsg  string
		wantLog  []string // the server log line carries the code and the detail
	}{
		{
			name:     "no attempt on that date",
			req:      &apiv1.OverrideAnswerRequest{NoteId: noteID, LearnedAt: "2020-01-01", MarkCorrect: &markIncorrect},
			wantCode: connect.CodeNotFound,
			wantMsg:  "Couldn't mark this answer incorrect. (Error OVR-102)",
			wantLog:  []string{"code=OVR-102", "learned_at=2020-01-01", "notebook=test-vocab", "has no notebook attempt dated 2020-01-01"},
		},
		{
			name:     "no mark_correct",
			req:      &apiv1.OverrideAnswerRequest{NoteId: noteID, LearnedAt: learnedAt},
			wantCode: connect.CodeInvalidArgument,
			wantMsg:  "mark_correct is required",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			logs := captureLogs(t)
			_, err := handler.OverrideAnswer(context.Background(), connect.NewRequest(tt.req))
			require.Error(t, err)
			assert.Equal(t, tt.wantCode, connect.CodeOf(err))
			assert.Contains(t, rpcMessage(t, err), tt.wantMsg)
			for _, want := range tt.wantLog {
				assert.Contains(t, logs.String(), want)
			}
			assert.NotContains(t, rpcMessage(t, err), "2020-01-01", "the learner never sees attempt dates")
			assert.NotContains(t, rpcMessage(t, err), "test-vocab", "…or notebook ids")
		})
	}
}

func TestQuizHandler_UndoOverrideAnswer_FromSession(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	// Start a quiz to populate the note store
	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	// Submit a correct answer
	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "Good.", Quality: 4},
					},
				},
			},
		}, nil,
	)
	submitResp, err := handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         noteID,
			Answer:         "a fortunate discovery by accident",
			ResponseTimeMs: 1000,
		}),
	)
	require.NoError(t, err)
	learnedAt := submitResp.Msg.GetLearnedAt()
	markIncorrect := false

	// Override the answer
	overrideResp, err := handler.OverrideAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.OverrideAnswerRequest{
			NoteId: noteID, LearnedAt: learnedAt, MarkCorrect: &markIncorrect,
		}),
	)
	require.NoError(t, err)

	// Undo the override
	undo := &apiv1.UndoOverrideAnswerRequest{
		NoteId:               noteID,
		LearnedAt:            learnedAt,
		OriginalQuality:      overrideResp.Msg.GetOriginalQuality(),
		OriginalStatus:       overrideResp.Msg.GetOriginalStatus(),
		OriginalIntervalDays: overrideResp.Msg.GetOriginalIntervalDays(),
	}
	resp, err := handler.UndoOverrideAnswer(context.Background(), connect.NewRequest(undo))
	require.NoError(t, err)
	assert.True(t, resp.Msg.GetCorrect(), "undo restores the original correct answer")
	assert.NotEmpty(t, resp.Msg.GetNextReviewDate())

	// Undo of an attempt that isn't there is an error, never an empty success.
	undo.LearnedAt = "2020-01-01"
	_, err = handler.UndoOverrideAnswer(context.Background(), connect.NewRequest(undo))
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Equal(t, "Couldn't undo this change. (Error OVR-108)", rpcMessage(t, err))
}

func TestQuizHandler_OverrideAnswer_WithDBFallback(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, learningDir := newTestHandlerWithFixtures(t, mockClient)

	// Start a quiz, submit answer, then clear session to simulate session expiry
	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "Good.", Quality: 4},
					},
				},
			},
		}, nil,
	)
	submitResp, err := handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         noteID,
			Answer:         "a fortunate discovery by accident",
			ResponseTimeMs: 1000,
		}),
	)
	require.NoError(t, err)
	learnedAt := submitResp.Msg.GetLearnedAt()
	markIncorrect := false

	// Clear the session store to simulate session expiry
	handler.mu.Lock()
	handler.noteStore = make(map[int64]quiz.Card)
	handler.mu.Unlock()

	// Without a noteRepository, the override should fail with NOT_FOUND and
	// say in plain words, with an error code, that nothing was changed.
	_, err = handler.OverrideAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.OverrideAnswerRequest{
			NoteId: noteID, LearnedAt: learnedAt, MarkCorrect: &markIncorrect,
		}),
	)
	require.Error(t, err)
	assert.Equal(t, connect.CodeNotFound, connect.CodeOf(err))
	assert.Equal(t, "Couldn't mark this answer incorrect. (Error ACT-102)", rpcMessage(t, err))

	// Set up a mock note repository
	mockRepo := mock_notebook.NewMockNoteRepository(ctrl)
	handler.SetNoteRepository(mockRepo)

	mockRepo.EXPECT().FindByID(gomock.Any(), noteID).Return(&notebook.NoteRecord{
		ID:      noteID,
		Usage:   "serendipity",
		Entry:   "serendipity",
		Meaning: "a fortunate discovery by accident",
		NotebookNotes: []notebook.NotebookNote{
			{
				NotebookID: "test-vocab",
				Group:      "flashcards",
				Subgroup:   "",
			},
		},
	}, nil)

	// With DB fallback, override should work
	resp, err := handler.OverrideAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.OverrideAnswerRequest{
			NoteId: noteID, LearnedAt: learnedAt, MarkCorrect: &markIncorrect,
		}),
	)
	require.NoError(t, err)
	assert.NotEmpty(t, resp.Msg.GetNextReviewDate())

	// Verify learning history file was updated
	historyPath := filepath.Join(learningDir, "test-vocab.yml")
	_, err = os.Stat(historyPath)
	assert.NoError(t, err)
}

func TestQuizHandler_SkipWord_WithCustomDate(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockClient := mock_inference.NewMockClient(ctrl)
	handler, _ := newTestHandlerWithFixtures(t, mockClient)

	// Start quiz and submit answer
	startResp, err := handler.StartQuiz(
		context.Background(),
		connect.NewRequest(&apiv1.StartQuizRequest{
			NotebookIds:      []string{"test-vocab"},
			IncludeUnstudied: true,
		}),
	)
	require.NoError(t, err)
	noteID := startResp.Msg.GetFlashcards()[0].GetNoteId()

	mockClient.EXPECT().AnswerMeanings(gomock.Any(), gomock.Any()).Return(
		inference.AnswerMeaningsResponse{
			Answers: []inference.AnswerMeaning{
				{
					Expression: "serendipity",
					Meaning:    "a fortunate discovery by accident",
					AnswersForContext: []inference.AnswersForContext{
						{Correct: true, Reason: "Good.", Quality: 4},
					},
				},
			},
		}, nil,
	)
	_, err = handler.SubmitAnswer(
		context.Background(),
		connect.NewRequest(&apiv1.SubmitAnswerRequest{
			NoteId:         noteID,
			Answer:         "a fortunate discovery by accident",
			ResponseTimeMs: 1000,
		}),
	)
	require.NoError(t, err)

	// Skip with a custom date
	resp, err := handler.SkipWord(
		context.Background(),
		connect.NewRequest(&apiv1.SkipWordRequest{
			NoteId:    noteID,
			QuizTypes: []apiv1.QuizType{apiv1.QuizType_QUIZ_TYPE_STANDARD},
			SkipUntil: "2027-01-01",
		}),
	)
	require.NoError(t, err)
	assert.NotNil(t, resp)
}

// TestResolveBatch pins that every answer whose card can't be found carries an
// error with the code of why, in request order, while the resolvable answers still
// resolve — no answer is silently dropped.
func TestResolveBatch(t *testing.T) {
	ctrl := gomock.NewController(t)
	handler := newTestHandler(t, mock_inference.NewMockClient(ctrl))
	mockRepo := mock_notebook.NewMockNoteRepository(ctrl)
	handler.SetNoteRepository(mockRepo)
	store := map[int64]quiz.Card{sessionIDBase + 1: {Entry: "from the session"}}
	// One lookup for every answer not in the store; 10 and 11 aren't found.
	mockRepo.EXPECT().FindByIDs(gomock.Any(), []int64{10, 11, 12, 13}).Return([]notebook.NoteRecord{
		{ID: 13, Entry: "lose one's temper"}, {ID: 12, Entry: "break the ice"},
	}, nil)

	noteIDs := []int64{sessionIDBase + 1, sessionIDBase + 2, 10, 11, 12, 13}
	var gotNotes []string
	cards, errs := resolveBatch(context.Background(), handler, store, noteIDs, make([]string, len(noteIDs)),
		func(notes []*notebook.NoteRecord, _ []string) ([]quiz.Card, []error) {
			for _, n := range notes {
				gotNotes = append(gotNotes, n.Entry)
			}
			return []quiz.Card{{Entry: "break the ice"}, {}}, []error{nil, errors.New("not a quiz card")}
		})

	assert.Equal(t, []string{"break the ice", "lose one's temper"}, gotNotes, "only found notes are resolved, in order")
	require.Len(t, errs, len(noteIDs))
	assert.NoError(t, errs[0])
	assert.Equal(t, "from the session", cards[0].Entry)
	assert.Equal(t, apperr.SaveSessionGone, apperr.CodeOf(errs[1]))
	assert.Equal(t, apperr.SaveNoteMissing, apperr.CodeOf(errs[2]))
	assert.Equal(t, apperr.SaveNoteMissing, apperr.CodeOf(errs[3]))
	assert.NoError(t, errs[4])
	assert.Equal(t, "break the ice", cards[4].Entry)
	assert.EqualError(t, errs[5], "not a quiz card")

	t.Run("a failed lookup is reported on every answer that needed it", func(t *testing.T) {
		mockRepo.EXPECT().FindByIDs(gomock.Any(), []int64{20, 21}).Return(nil, assert.AnError)
		_, errs := resolveBatch(context.Background(), handler, store, []int64{sessionIDBase + 1, 20, 21}, make([]string, 3),
			func([]*notebook.NoteRecord, []string) ([]quiz.Card, []error) {
				t.Fatal("nothing is resolved when the lookup failed")
				return nil, nil
			})
		assert.NoError(t, errs[0], "a card from the store still resolves")
		for _, err := range errs[1:] {
			assert.Equal(t, apperr.SaveNoteLookupFailed, apperr.CodeOf(err))
			assert.ErrorIs(t, err, assert.AnError, "the detail keeps the lookup failure for the log")
		}
	})

	t.Run("no note database", func(t *testing.T) {
		bare := newTestHandler(t, mock_inference.NewMockClient(ctrl))
		_, errs := resolveBatch(context.Background(), bare, store, []int64{7}, []string{""},
			func([]*notebook.NoteRecord, []string) ([]quiz.Card, []error) {
				t.Fatal("must not resolve without a note database")
				return nil, nil
			})
		assert.Equal(t, apperr.SaveNoDatabase, apperr.CodeOf(errs[0]))
	})
}

func TestToProtoWordDetail_Note(t *testing.T) {
	const note = "Link: carrying → moving things between places."
	tests := []struct {
		name string
		in   quiz.WordDetail
		want *apiv1.WordDetail
	}{
		{name: "a note alone is a word detail", in: quiz.WordDetail{Note: note}, want: &apiv1.WordDetail{Note: note}},
		{name: "nothing at all is no word detail", in: quiz.WordDetail{}, want: nil},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			assert.True(t, proto.Equal(tt.want, toProtoWordDetail(tt.in)), "got %v", toProtoWordDetail(tt.in))
		})
	}
}
