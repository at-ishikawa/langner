package learning

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gopkg.in/yaml.v3"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/notebook"
)

func TestYAMLLearningRepository_FindByNotebookID(t *testing.T) {
	tests := []struct {
		name       string
		setupDir   func(t *testing.T) string
		notebookID string
		want       []notebook.LearningHistoryExpression
		wantErr    bool
	}{
		{
			name: "flashcard type returns top-level expressions",
			setupDir: func(t *testing.T) string {
				dir := t.TempDir()
				content := `- metadata:
    id: "notebook-1"
    title: "Common Idioms"
    type: "flashcard"
  expressions:
    - expression: "break the ice"
      learned_logs: []
    - expression: "lose one's temper"
      learned_logs: []
`
				require.NoError(t, os.WriteFile(filepath.Join(dir, "idioms.yml"), []byte(content), 0644))
				return dir
			},
			notebookID: "notebook-1",
			want: []notebook.LearningHistoryExpression{
				{Expression: "break the ice", LearnedLogs: []notebook.LearningRecord{}},
				{Expression: "lose one's temper", LearnedLogs: []notebook.LearningRecord{}},
			},
		},
		{
			name: "story type returns expressions from all scenes",
			setupDir: func(t *testing.T) string {
				dir := t.TempDir()
				content := `- metadata:
    id: "notebook-2"
    title: "Story Notebook"
  scenes:
    - metadata:
        title: "Scene 1"
      expressions:
        - expression: "take a break"
          learned_logs: []
    - metadata:
        title: "Scene 2"
      expressions:
        - expression: "hit the road"
          learned_logs: []
`
				require.NoError(t, os.WriteFile(filepath.Join(dir, "stories.yml"), []byte(content), 0644))
				return dir
			},
			notebookID: "notebook-2",
			want: []notebook.LearningHistoryExpression{
				{Expression: "take a break", LearnedLogs: []notebook.LearningRecord{}},
				{Expression: "hit the road", LearnedLogs: []notebook.LearningRecord{}},
			},
		},
		{
			name: "no matching notebook returns nil",
			setupDir: func(t *testing.T) string {
				dir := t.TempDir()
				content := `- metadata:
    id: "notebook-1"
    title: "Common Idioms"
    type: "flashcard"
  expressions:
    - expression: "break the ice"
      learned_logs: []
`
				require.NoError(t, os.WriteFile(filepath.Join(dir, "idioms.yml"), []byte(content), 0644))
				return dir
			},
			notebookID: "nonexistent-id",
		},
		{
			// A nonexistent learning_notes directory yields an empty result
			// (no error) so a not-yet-created directory can't break the read
			// path or callers like GetQuizOptions.
			name: "nonexistent directory returns empty",
			setupDir: func(t *testing.T) string {
				return filepath.Join(t.TempDir(), "nonexistent")
			},
			notebookID: "notebook-1",
			want:       nil,
			wantErr:    false,
		},
		{
			name: "multiple entries only matching returned",
			setupDir: func(t *testing.T) string {
				dir := t.TempDir()
				content := `- metadata:
    id: "notebook-1"
    title: "Common Idioms"
    type: "flashcard"
  expressions:
    - expression: "break the ice"
      learned_logs: []
- metadata:
    id: "notebook-2"
    title: "Advanced Phrases"
    type: "flashcard"
  expressions:
    - expression: "hit the nail on the head"
      learned_logs: []
`
				require.NoError(t, os.WriteFile(filepath.Join(dir, "mixed.yml"), []byte(content), 0644))
				return dir
			},
			notebookID: "notebook-1",
			want: []notebook.LearningHistoryExpression{
				{Expression: "break the ice", LearnedLogs: []notebook.LearningRecord{}},
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := tt.setupDir(t)
			repo := NewYAMLLearningRepository(dir, nil)

			got, err := repo.FindByNotebookID(tt.notebookID)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, tt.want, got)
		})
	}
}

func TestYAMLLearningRepository_WriteAll(t *testing.T) {
	baseTime := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)

	tests := []struct {
		name    string
		notes   []notebook.NoteRecord
		logs    []LearningLog
		verify  func(t *testing.T, outputDir string)
		wantErr bool
	}{
		{
			name: "story learning history with scenes",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "story", NotebookID: "test-series", Group: "Episode 1", Subgroup: "Opening Scene"},
					},
				},
				{
					ID:    2,
					Entry: "lose one's temper",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "story", NotebookID: "test-series", Group: "Episode 1", Subgroup: "Conflict Scene"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "understood", LearnedAt: baseTime, Quality: 4, ResponseTimeMs: 1500, QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "test-series"},
				{NoteID: 2, Status: "misunderstood", LearnedAt: baseTime.Add(time.Hour), Quality: 2, ResponseTimeMs: 3000, QuizType: "notebook", IntervalDays: 1, SourceNotebookID: "test-series"},
			},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "test-series.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 1)

				h := histories[0]
				assert.Equal(t, "test-series", h.Metadata.NotebookID)
				assert.Equal(t, "Episode 1", h.Metadata.Title)
				assert.Equal(t, "", h.Metadata.Type)

				require.Len(t, h.Scenes, 2)
				assert.Equal(t, "Opening Scene", h.Scenes[0].Metadata.Title)
				require.Len(t, h.Scenes[0].Expressions, 1)
				assert.Equal(t, "break the ice", h.Scenes[0].Expressions[0].Expression)
				require.Len(t, h.Scenes[0].Expressions[0].LearnedLogs, 1)
				assert.Equal(t, notebook.LearnedStatus("understood"), h.Scenes[0].Expressions[0].LearnedLogs[0].Status)
				assert.Equal(t, 4, h.Scenes[0].Expressions[0].LearnedLogs[0].Quality)
				assert.Equal(t, int64(1500), h.Scenes[0].Expressions[0].LearnedLogs[0].ResponseTimeMs)
				assert.Equal(t, "notebook", h.Scenes[0].Expressions[0].LearnedLogs[0].QuizType)
				assert.Equal(t, 7, h.Scenes[0].Expressions[0].LearnedLogs[0].IntervalDays)

				assert.Equal(t, "Conflict Scene", h.Scenes[1].Metadata.Title)
				require.Len(t, h.Scenes[1].Expressions, 1)
				assert.Equal(t, "lose one's temper", h.Scenes[1].Expressions[0].Expression)
			},
		},
		{
			name: "flashcard learning history with flat expressions",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Common Idioms"},
					},
				},
				{
					ID:    2,
					Entry: "lose one's temper",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Common Idioms"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "understood", LearnedAt: baseTime, Quality: 4, ResponseTimeMs: 1500, QuizType: "notebook", IntervalDays: 7, SourceNotebookID: "vocab-cards"},
				{NoteID: 2, Status: "misunderstood", LearnedAt: baseTime, Quality: 2, ResponseTimeMs: 3000, QuizType: "notebook", IntervalDays: 1, SourceNotebookID: "vocab-cards"},
			},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 1)

				h := histories[0]
				assert.Equal(t, "vocab-cards", h.Metadata.NotebookID)
				assert.Equal(t, "Common Idioms", h.Metadata.Title)
				assert.Equal(t, "flashcard", h.Metadata.Type)
				assert.Empty(t, h.Scenes)

				require.Len(t, h.Expressions, 2)
				assert.Equal(t, "break the ice", h.Expressions[0].Expression)
				assert.Equal(t, "lose one's temper", h.Expressions[1].Expression)
			},
		},
		{
			name: "reverse logs split correctly",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Idioms"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "understood", LearnedAt: baseTime, Quality: 4, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
				{NoteID: 1, Status: "understood", LearnedAt: baseTime.Add(time.Hour), Quality: 3, QuizType: "reverse", SourceNotebookID: "vocab-cards"},
			},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 1)
				require.Len(t, histories[0].Expressions, 1)

				expr := histories[0].Expressions[0]
				require.Len(t, expr.LearnedLogs, 1)
				assert.Equal(t, "notebook", expr.LearnedLogs[0].QuizType)
				require.Len(t, expr.ReverseLogs, 1)
				assert.Equal(t, "reverse", expr.ReverseLogs[0].QuizType)
			},
		},
		{
			name: "multiple logs per quiz type split correctly",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Idioms"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "misunderstood", LearnedAt: baseTime, Quality: 2, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
				{NoteID: 1, Status: "understood", LearnedAt: baseTime.Add(24 * time.Hour), Quality: 4, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
				{NoteID: 1, Status: "misunderstood", LearnedAt: baseTime, Quality: 1, QuizType: "reverse", SourceNotebookID: "vocab-cards"},
				{NoteID: 1, Status: "understood", LearnedAt: baseTime.Add(24 * time.Hour), Quality: 5, QuizType: "reverse", SourceNotebookID: "vocab-cards"},
			},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 1)

				expr := histories[0].Expressions[0]
				require.Len(t, expr.LearnedLogs, 2)
				require.Len(t, expr.ReverseLogs, 2)
			},
		},
		{
			name: "logs sorted newest first",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Idioms"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "misunderstood", LearnedAt: baseTime, Quality: 2, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
				{NoteID: 1, Status: "understood", LearnedAt: baseTime.Add(24 * time.Hour), Quality: 4, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
			},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 1)
				require.Len(t, histories[0].Expressions[0].LearnedLogs, 2)

				// Newest first
				assert.Equal(t, notebook.LearnedStatus("understood"), histories[0].Expressions[0].LearnedLogs[0].Status)
				assert.Equal(t, notebook.LearnedStatus("misunderstood"), histories[0].Expressions[0].LearnedLogs[1].Status)
			},
		},
		{
			name:  "empty logs produce no files",
			notes: []notebook.NoteRecord{},
			logs:  []LearningLog{},
			verify: func(t *testing.T, outputDir string) {
				_, err := os.Stat(filepath.Join(outputDir, "learning_notes"))
				assert.True(t, os.IsNotExist(err))
			},
		},
		{
			name: "multiple notebooks produce separate files",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "story", NotebookID: "series-a", Group: "Episode 1", Subgroup: "Scene 1"},
					},
				},
				{
					ID:    2,
					Entry: "lose one's temper",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Common Idioms"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "understood", LearnedAt: baseTime, Quality: 4, QuizType: "notebook", SourceNotebookID: "series-a"},
				{NoteID: 2, Status: "understood", LearnedAt: baseTime, Quality: 3, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
			},
			verify: func(t *testing.T, outputDir string) {
				// Verify both files exist
				fileA := filepath.Join(outputDir, "learning_notes", "series-a.yml")
				var historiesA []notebook.LearningHistory
				readYAMLHelper(t, fileA, &historiesA)
				require.Len(t, historiesA, 1)
				assert.Equal(t, "Episode 1", historiesA[0].Metadata.Title)
				assert.Equal(t, "", historiesA[0].Metadata.Type)

				fileB := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var historiesB []notebook.LearningHistory
				readYAMLHelper(t, fileB, &historiesB)
				require.Len(t, historiesB, 1)
				assert.Equal(t, "flashcard", historiesB[0].Metadata.Type)
			},
		},
		{
			name: "note with no logs still appears as expression",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Idioms"},
					},
				},
			},
			logs: []LearningLog{},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 1)
				require.Len(t, histories[0].Expressions, 1)
				assert.Equal(t, "break the ice", histories[0].Expressions[0].Expression)
				assert.Empty(t, histories[0].Expressions[0].LearnedLogs)
				assert.Empty(t, histories[0].Expressions[0].ReverseLogs)
			},
		},
		{
			name: "note in multiple notebooks has logs only in source notebook",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "story", NotebookID: "series-a", Group: "Episode 1", Subgroup: "Scene 1"},
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Idioms"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "understood", LearnedAt: baseTime, Quality: 4, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
			},
			verify: func(t *testing.T, outputDir string) {
				// series-a gets the expression but no logs (logs came from vocab-cards)
				fileA := filepath.Join(outputDir, "learning_notes", "series-a.yml")
				var historiesA []notebook.LearningHistory
				readYAMLHelper(t, fileA, &historiesA)
				require.Len(t, historiesA, 1)
				require.Len(t, historiesA[0].Scenes, 1)
				assert.Equal(t, "break the ice", historiesA[0].Scenes[0].Expressions[0].Expression)
				assert.Empty(t, historiesA[0].Scenes[0].Expressions[0].LearnedLogs)

				// vocab-cards gets the expression with logs (matching source_notebook_id)
				fileB := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var historiesB []notebook.LearningHistory
				readYAMLHelper(t, fileB, &historiesB)
				require.Len(t, historiesB, 1)
				require.Len(t, historiesB[0].Expressions, 1)
				assert.Equal(t, "break the ice", historiesB[0].Expressions[0].Expression)
				require.Len(t, historiesB[0].Expressions[0].LearnedLogs, 1)
				assert.Equal(t, notebook.LearnedStatus("understood"), historiesB[0].Expressions[0].LearnedLogs[0].Status)
			},
		},
		{
			name: "multiple events in story produce separate histories",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "story", NotebookID: "test-series", Group: "Episode 1", Subgroup: "Scene 1"},
					},
				},
				{
					ID:    2,
					Entry: "lose one's temper",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "story", NotebookID: "test-series", Group: "Episode 2", Subgroup: "Scene 1"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "understood", LearnedAt: baseTime, Quality: 4, QuizType: "notebook", SourceNotebookID: "test-series"},
				{NoteID: 2, Status: "understood", LearnedAt: baseTime, Quality: 3, QuizType: "notebook", SourceNotebookID: "test-series"},
			},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "test-series.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 2)
				assert.Equal(t, "Episode 1", histories[0].Metadata.Title)
				assert.Equal(t, "Episode 2", histories[1].Metadata.Title)
			},
		},
		{
			name: "multiple flashcard groups produce separate histories",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Idioms"},
					},
				},
				{
					ID:    2,
					Entry: "resilient",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Adjectives"},
					},
				},
			},
			logs: []LearningLog{
				{NoteID: 1, Status: "understood", LearnedAt: baseTime, Quality: 4, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
				{NoteID: 2, Status: "understood", LearnedAt: baseTime, Quality: 3, QuizType: "notebook", SourceNotebookID: "vocab-cards"},
			},
			verify: func(t *testing.T, outputDir string) {
				filePath := filepath.Join(outputDir, "learning_notes", "vocab-cards.yml")
				var histories []notebook.LearningHistory
				readYAMLHelper(t, filePath, &histories)
				require.Len(t, histories, 2)
				assert.Equal(t, "Idioms", histories[0].Metadata.Title)
				assert.Equal(t, "Adjectives", histories[1].Metadata.Title)
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			outputDir := t.TempDir()
			repo := NewYAMLLearningRepositoryWriter(outputDir)

			err := repo.WriteAll(tt.notes, tt.logs, nil)
			if tt.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			tt.verify(t, outputDir)
		})
	}
}

func TestYAMLLearningRepository_WriteAll_errors(t *testing.T) {
	tests := []struct {
		name  string
		notes []notebook.NoteRecord
		logs  []LearningLog
	}{
		{
			name: "write error on invalid path",
			notes: []notebook.NoteRecord{
				{
					ID:    1,
					Entry: "break the ice",
					NotebookNotes: []notebook.NotebookNote{
						{NotebookType: "flashcard", NotebookID: "vocab-cards", Group: "Idioms"},
					},
				},
			},
			logs: []LearningLog{},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			repo := NewYAMLLearningRepositoryWriter("/dev/null/invalid")
			err := repo.WriteAll(tt.notes, tt.logs, nil)
			assert.Error(t, err)
		})
	}
}

// readYAMLHelper is a test helper that reads and unmarshals a YAML file.
func readYAMLHelper(t *testing.T, path string, dest interface{}) {
	t.Helper()
	data, err := os.ReadFile(path)
	require.NoError(t, err, "read file %s", path)
	require.NoError(t, yaml.Unmarshal(data, dest), "unmarshal %s", path)
}

// TestYAMLLearningRepository_Create_PreservesSkippedSiblings reproduces the
// user-reported scenario where a vocab quiz answer commit appears to
// delete a previously-skipped sibling word. Sets up a learning_notes file
// with two entries in the same scene: a skip-only stub (mirrors the
// "introvert" / "extrovert" stubs left behind by per-type skip checks on
// the notebook UI) and a sibling to be answered. Calls Create for the
// sibling and verifies the stub plus its SkippedAt round-trip.
func TestYAMLLearningRepository_Create_PreservesSkippedSiblings(t *testing.T) {
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "demo-book.yml"), []byte(`- metadata:
    id: demo-book
    title: "Session 1"
  scenes:
    - metadata:
        title: "demo-scene"
      expressions:
        - expression: skipped-stub
          learned_logs: []
          skipped_at:
            notebook: "2026-05-10T08:00:00Z"
            reverse: "2026-05-10T08:00:00Z"
        - expression: sibling-word
          learned_logs: []
`), 0o644))

	repo := NewYAMLLearningRepository(dir, nil)
	err := repo.Create(t.Context(), &LearningLog{
		Status:           "understood",
		LearnedAt:        time.Now(),
		Quality:          4,
		ResponseTimeMs:   2000,
		QuizType:         string(notebook.QuizTypeNotebook),
		SourceNotebookID: "demo-book",
		NotebookName:     "demo-book",
		StoryTitle:       "Session 1",
		SceneTitle:       "demo-scene",
		Expression:       "sibling-word",
		IsCorrect:        true,
		LearningNotesDir: dir,
	})
	require.NoError(t, err)

	raw, err := os.ReadFile(filepath.Join(dir, "demo-book.yml"))
	require.NoError(t, err)
	var histories []notebook.LearningHistory
	require.NoError(t, yaml.Unmarshal(raw, &histories))
	require.Len(t, histories, 1)
	require.Len(t, histories[0].Scenes, 1)
	scene := histories[0].Scenes[0]

	var stub, sibling *notebook.LearningHistoryExpression
	for i := range scene.Expressions {
		e := &scene.Expressions[i]
		switch e.Expression {
		case "skipped-stub":
			stub = e
		case "sibling-word":
			sibling = e
		}
	}
	require.NotNil(t, stub, "skipped-stub must survive the sibling's vocab quiz save")
	require.NotNil(t, sibling, "sibling-word must still exist after its own save")
	assert.True(t, stub.SkippedAt.IsSkippedAny(),
		"skipped-stub's SkippedAt must round-trip through Create — quiz writes "+
			"must not erase sibling-stub skips")
	assert.NotEmpty(t, sibling.LearnedLogs,
		"sibling-word must have its new learned log persisted")
}

// TestYAMLLearningRepository_WriteAll_RoutesQuizTypesToCorrectSlots pins
// the round-trip behaviour that validate-db relies on: logs in the DB
// carry a quiz_type column, and the YAML round-trip must land them in
// the matching YAML slot (LearnedLogs / ReverseLogs / EtymologyOriginLogs).
//
// The previous buildExpression sent ANYTHING not equal to "reverse" into
// LearnedLogs, so a word with etymology_origin_logs in source YAML came
// back with all its etymology logs merged into LearnedLogs on round-trip.
// User-reported as 10 mismatches from `langner migrate validate-db`
// (e.g. gauche source=1 / exported=8, peer source=3 / exported=13).
func TestYAMLLearningRepository_WriteAll_RoutesQuizTypesToCorrectSlots(t *testing.T) {
	baseTime := time.Date(2025, 1, 15, 10, 0, 0, 0, time.UTC)

	notes := []notebook.NoteRecord{{
		ID:    1,
		Entry: "demo-origin",
		NotebookNotes: []notebook.NotebookNote{
			{NotebookType: "story", NotebookID: "demo", Group: "Lesson 1", Subgroup: "Scene 1"},
		},
	}}
	// One log per quiz_type that has an unambiguous YAML slot.
	logs := []LearningLog{
		{NoteID: 1, Status: "understood", LearnedAt: baseTime, QuizType: "notebook", SourceNotebookID: "demo"},
		{NoteID: 1, Status: "understood", LearnedAt: baseTime.Add(time.Hour), QuizType: "freeform", SourceNotebookID: "demo"},
		{NoteID: 1, Status: "understood", LearnedAt: baseTime.Add(2 * time.Hour), QuizType: "reverse", SourceNotebookID: "demo"},
		{NoteID: 1, Status: "understood", LearnedAt: baseTime.Add(3 * time.Hour), QuizType: "etymology_origin", SourceNotebookID: "demo"},
	}

	outputDir := t.TempDir()
	repo := NewYAMLLearningRepositoryWriter(outputDir)
	require.NoError(t, repo.WriteAll(notes, logs, nil))

	var histories []notebook.LearningHistory
	readYAMLHelper(t, filepath.Join(outputDir, "learning_notes", "demo.yml"), &histories)
	require.Len(t, histories, 1)
	require.Len(t, histories[0].Scenes, 1)
	require.Len(t, histories[0].Scenes[0].Expressions, 1)
	expr := histories[0].Scenes[0].Expressions[0]

	assert.Len(t, expr.LearnedLogs, 2,
		"LearnedLogs carries the notebook (standard) AND freeform quiz_types — "+
			"etymology logs must NOT end up here")
	assert.Len(t, expr.ReverseLogs, 1, "reverse quiz_type → ReverseLogs")
	assert.Len(t, expr.EtymologyOriginLogs, 1,
		"etymology_origin quiz_type → EtymologyOriginLogs")
}

// TestYAMLLearningRepository_UpdateLog pins that the YAML store rewrites the
// matching attempt and returns ErrLogNotFound — leaving the file untouched —
// when no attempt matches, instead of reporting an empty success.
func TestYAMLLearningRepository_UpdateLog(t *testing.T) {
	const history = `- metadata:
    id: demo-book
    title: "Session 1"
  scenes:
    - metadata:
        title: "demo-scene"
      expressions:
        - expression: break the ice
          learned_logs:
            - status: misunderstood
              learned_at: "2026-06-29"
              quality: 1
              interval_days: 1
              quiz_type: notebook
`
	values := &UpdateLogValues{Status: "understood", Quality: 4, IntervalDays: 7}
	tests := []struct {
		name         string
		in           UpdateLogInput
		wantNotFound bool
		wantErr      bool
	}{
		{
			name: "matching attempt is rewritten",
			in:   UpdateLogInput{Expression: "break the ice", QuizType: "notebook", LearnedAt: time.Date(2026, 6, 29, 0, 0, 0, 0, time.UTC), Values: values},
		},
		{
			name:         "no attempt on that date",
			in:           UpdateLogInput{Expression: "break the ice", QuizType: "notebook", LearnedAt: time.Date(2026, 6, 30, 0, 0, 0, 0, time.UTC), Values: values},
			wantErr:      true,
			wantNotFound: true,
		},
		{
			name:         "no such expression",
			in:           UpdateLogInput{Expression: "lose one's temper", QuizType: "notebook", LearnedAt: time.Date(2026, 6, 29, 0, 0, 0, 0, time.UTC), Values: values},
			wantErr:      true,
			wantNotFound: true,
		},
		{
			name:    "no values",
			in:      UpdateLogInput{Expression: "break the ice", QuizType: "notebook", LearnedAt: time.Date(2026, 6, 29, 0, 0, 0, 0, time.UTC)},
			wantErr: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "demo-book.yml")
			require.NoError(t, os.WriteFile(path, []byte(history), 0o644))
			tt.in.NotebookName = "demo-book"

			res, err := NewYAMLLearningRepository(dir, nil).UpdateLog(t.Context(), tt.in)
			raw, readErr := os.ReadFile(path)
			require.NoError(t, readErr)
			if tt.wantErr {
				require.Error(t, err)
				assert.Equal(t, tt.wantNotFound, errors.Is(err, ErrLogNotFound))
				if tt.wantNotFound {
					assert.Equal(t, apperr.OverrideYAMLNoAttempt, apperr.CodeOf(err))
				}
				assert.Equal(t, history, string(raw), "a failed override must not touch the file")
				return
			}
			require.NoError(t, err)
			assert.Equal(t, "misunderstood", res.OriginalStatus)
			assert.Equal(t, "understood", res.NewStatus)
			assert.Contains(t, string(raw), "status: understood")
		})
	}
}
