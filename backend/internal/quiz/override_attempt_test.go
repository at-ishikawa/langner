package quiz

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/at-ishikawa/langner/internal/apperr"
	"github.com/at-ishikawa/langner/internal/config"
	"github.com/at-ishikawa/langner/internal/learning"
	"github.com/at-ishikawa/langner/internal/notebook"
)

// attemptRepo is an in-memory learning repository whose rows have ids, like
// the database: it implements learning.AttemptStore over logs.
type attemptRepo struct {
	learning.LearningRepository
	logs []learning.LearningLog
}

func (r *attemptRepo) find(userID, id int64) int {
	for i, l := range r.logs {
		if l.ID == id && l.UserID == userID {
			return i
		}
	}
	return -1
}

func (r *attemptRepo) FindAttemptSeries(_ context.Context, userID, attemptID int64) (learning.LearningLog, []learning.LearningLog, error) {
	i := r.find(userID, attemptID)
	if i < 0 {
		return learning.LearningLog{}, nil, learning.NotFound(apperr.OverrideAttemptNotFound, "no log %d", attemptID)
	}
	attempt := r.logs[i]
	var series []learning.LearningLog
	for _, l := range r.logs {
		if l.UserID == userID && l.NoteID == attempt.NoteID &&
			notebook.LogSlot(notebook.QuizType(l.QuizType)) == notebook.LogSlot(notebook.QuizType(attempt.QuizType)) {
			series = append([]learning.LearningLog{l}, series...) // logs are oldest first
		}
	}
	return attempt, series, nil
}

func (r *attemptRepo) UpdateAttempt(_ context.Context, userID, attemptID int64, v learning.UpdateLogValues) (learning.UpdateLogResult, error) {
	i := r.find(userID, attemptID)
	if i < 0 {
		return learning.UpdateLogResult{}, learning.NotFound(apperr.OverrideAttemptNotFound, "no log %d", attemptID)
	}
	old := r.logs[i]
	r.logs[i].Status, r.logs[i].Quality, r.logs[i].IntervalDays = v.Status, v.Quality, v.IntervalDays
	return learning.UpdateLogResult{
		OriginalStatus: old.Status, OriginalQuality: old.Quality, OriginalIntervalDays: old.IntervalDays,
		NewStatus: v.Status, NewQuality: v.Quality, NewIntervalDays: v.IntervalDays,
		NewNextReviewDate: old.LearnedAt.AddDate(0, 0, v.IntervalDays).Format("2006-01-02"),
	}, nil
}

// TestService_OverrideAnswer_ByAttemptID pins that Mark as correct / incorrect
// and Undo with an attempt id rewrite exactly that row of the caller's — no
// word or date lookup — and reschedule it from the attempts before it.
func TestService_OverrideAnswer_ByAttemptID(t *testing.T) {
	const userID, otherUserID = 7, 8
	day := func(d int) time.Time { return time.Date(2026, 6, d, 10, 0, 0, 0, time.UTC) }
	// note 1's standard series: correct (→7), correct (→30), then the attempt
	// just answered wrong (id 13). A reverse attempt and another user's
	// attempt of the same note are newer but in other series.
	seed := func() *attemptRepo {
		return &attemptRepo{logs: []learning.LearningLog{
			{ID: 10, UserID: userID, NoteID: 1, QuizType: "notebook", Status: "understood", Quality: 4, IntervalDays: 7, LearnedAt: day(1)},
			{ID: 11, UserID: userID, NoteID: 1, QuizType: "freeform", Status: "usable", Quality: 4, IntervalDays: 30, LearnedAt: day(9)},
			{ID: 13, UserID: userID, NoteID: 1, QuizType: "notebook", Status: "misunderstood", Quality: 1, IntervalDays: 7, LearnedAt: day(41)},
			{ID: 14, UserID: userID, NoteID: 1, QuizType: "reverse", Status: "misunderstood", Quality: 1, IntervalDays: 1, LearnedAt: day(42)},
			{ID: 15, UserID: otherUserID, NoteID: 1, QuizType: "notebook", Status: "misunderstood", Quality: 1, IntervalDays: 1, LearnedAt: day(42)},
		}}
	}
	newService := func(repo *attemptRepo) *Service {
		return NewService(config.NotebooksConfig{}, nil, nil, repo,
			config.QuizConfig{Algorithm: "fixed", FixedIntervals: []int{1, 7, 30, 90, 365}})
	}
	markCorrect, markIncorrect := true, false

	t.Run("mark correct rewrites the attempt with the interval of a correct answer", func(t *testing.T) {
		repo := seed()
		res, err := newService(repo).OverrideAnswer(userID, CardInfo{AttemptID: 13, MarkCorrect: &markCorrect}, notebook.QuizTypeNotebook)
		require.NoError(t, err)
		got := repo.logs[2]
		assert.Equal(t, "understood", got.Status)
		assert.Equal(t, 4, got.Quality)
		assert.Equal(t, 90, got.IntervalDays, "a correct answer after 30 days advances to 90")
		assert.Equal(t, day(41).AddDate(0, 0, 90).Format("2006-01-02"), res.NextReviewDate)
		assert.Equal(t, OverrideResult{NextReviewDate: res.NextReviewDate, OriginalQuality: 1, OriginalStatus: "misunderstood", OriginalIntervalDays: 7}, res)
		assert.Equal(t, seed().logs[3:], repo.logs[3:], "other series are untouched")
	})

	t.Run("mark incorrect lapses one level from the earlier attempts", func(t *testing.T) {
		repo := seed()
		repo.logs[2].Status, repo.logs[2].Quality, repo.logs[2].IntervalDays = "understood", 4, 90
		_, err := newService(repo).OverrideAnswer(userID, CardInfo{AttemptID: 13, MarkCorrect: &markIncorrect}, notebook.QuizTypeNotebook)
		require.NoError(t, err)
		assert.Equal(t, "misunderstood", repo.logs[2].Status)
		assert.Equal(t, 1, repo.logs[2].Quality)
		assert.Equal(t, 7, repo.logs[2].IntervalDays, "a wrong answer after 30 days moves one level down")
	})

	t.Run("undo writes the originals back", func(t *testing.T) {
		repo := seed()
		svc := newService(repo)
		res, err := svc.OverrideAnswer(userID, CardInfo{AttemptID: 13, MarkCorrect: &markCorrect}, notebook.QuizTypeNotebook)
		require.NoError(t, err)
		correct, next, err := svc.UndoOverrideAnswer(userID, CardInfo{
			AttemptID: 13, OriginalStatus: res.OriginalStatus, OriginalQuality: res.OriginalQuality, OriginalIntervalDays: res.OriginalIntervalDays,
		}, notebook.QuizTypeNotebook)
		require.NoError(t, err)
		assert.Equal(t, seed().logs, repo.logs)
		assert.False(t, correct)
		assert.Equal(t, day(41).AddDate(0, 0, 7).Format("2006-01-02"), next)
	})

	t.Run("the word and date are not used", func(t *testing.T) {
		repo := seed()
		info := CardInfo{AttemptID: 13, MarkCorrect: &markCorrect, NotebookName: "no-such-notebook", Expression: "no such word", LearnedAt: "2001-01-01"}
		_, err := newService(repo).OverrideAnswer(userID, info, notebook.QuizTypeNotebook)
		require.NoError(t, err)
		assert.Equal(t, "understood", repo.logs[2].Status)
	})

	failures := []struct {
		name      string
		userID    int64
		attemptID int64
		quizType  notebook.QuizType
		code      apperr.Code
		is        error
	}{
		{name: "an attempt that doesn't exist", userID: userID, attemptID: 99, quizType: notebook.QuizTypeNotebook, code: apperr.OverrideAttemptNotFound, is: learning.ErrLogNotFound},
		{name: "another user's attempt", userID: userID, attemptID: 15, quizType: notebook.QuizTypeNotebook, code: apperr.OverrideAttemptNotFound, is: learning.ErrLogNotFound},
		{name: "an attempt of another quiz type", userID: userID, attemptID: 13, quizType: notebook.QuizTypeReverse, code: apperr.OverrideAttemptWrongQuizType, is: ErrOverrideWrongQuizType},
		{name: "an attempt that isn't the newest of its series", userID: userID, attemptID: 10, quizType: notebook.QuizTypeNotebook, code: apperr.OverrideNotLatest, is: ErrOverrideNotLatest},
	}
	for _, tt := range failures {
		t.Run(tt.name+" is refused and nothing changes", func(t *testing.T) {
			repo := seed()
			svc := newService(repo)
			_, err := svc.OverrideAnswer(tt.userID, CardInfo{AttemptID: tt.attemptID, MarkCorrect: &markCorrect}, tt.quizType)
			require.ErrorIs(t, err, tt.is)
			assert.Equal(t, tt.code, apperr.CodeOf(err))
			assert.Equal(t, seed().logs, repo.logs)

			if tt.code == apperr.OverrideNotLatest {
				return // undo doesn't require the newest attempt
			}
			_, _, err = svc.UndoOverrideAnswer(tt.userID, CardInfo{AttemptID: tt.attemptID, OriginalStatus: "understood", OriginalQuality: 4, OriginalIntervalDays: 30}, tt.quizType)
			require.ErrorIs(t, err, tt.is)
			assert.Equal(t, tt.code, apperr.CodeOf(err))
			assert.Equal(t, seed().logs, repo.logs)
		})
	}
}
