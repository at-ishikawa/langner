package apperr

// Code identifies one failure cause. The learner sees it on screen and the
// server logs it (key "code") next to the full detail, so searching the logs
// for a code a learner reports finds the cause. Codes are stable: never
// renumber or reuse one — add a new code for a new cause.
type Code string

// Unknown is an error that carries no code. Every failure shown to the learner
// should have its own code, so seeing this one is a bug.
const Unknown Code = "ERR-000"

// OVR — Mark as correct / incorrect or Undo couldn't rewrite the attempt.
const (
	// OverrideFailed is an unexpected failure (loading the history, a database
	// error) while marking an answer correct / incorrect or undoing that.
	OverrideFailed Code = "OVR-100"
	// OverrideNotInHistory: the word is not in the learning history of its
	// notebook (looked up by sense id, then by expression).
	OverrideNotInHistory Code = "OVR-101"
	// OverrideNoAttemptOnDate: the word's history has no attempt of the quiz
	// type on the date of the answer that was clicked.
	OverrideNoAttemptOnDate Code = "OVR-102"
	// OverrideNotLatest: the clicked attempt is not the word's newest attempt
	// of its quiz type; only the newest can be changed.
	OverrideNotLatest Code = "OVR-103"
	// OverrideDBNoGrammarCorrection: the database has no grammar correction
	// with the notebook + sense id of the blank.
	OverrideDBNoGrammarCorrection Code = "OVR-104"
	// OverrideDBNoNoteForSenseID: the database has no note with the card's
	// sense id.
	OverrideDBNoNoteForSenseID Code = "OVR-105"
	// OverrideDBNoNoteForExpression: the database has no note with the card's
	// expression (id-less card).
	OverrideDBNoNoteForExpression Code = "OVR-106"
	// OverrideDBNoAttemptOnDate: the database has no learning log of the note,
	// quiz type and user on the date of the clicked answer.
	OverrideDBNoAttemptOnDate Code = "OVR-107"
	// OverrideYAMLNoAttempt: the YAML learning history has no log entry that
	// matches the card and the date of the clicked answer.
	OverrideYAMLNoAttempt Code = "OVR-108"
	// OverrideAttemptNotFound: the database has no learning log with the
	// result's attempt id that belongs to the signed-in user.
	OverrideAttemptNotFound Code = "OVR-109"
	// OverrideAttemptWrongQuizType: the attempt with the result's id was saved
	// by another quiz type than the one the result belongs to.
	OverrideAttemptWrongQuizType Code = "OVR-110"
)

// ACT — Mark as correct / incorrect, Undo, Exclude or Resume couldn't find the
// word the card's id refers to.
const (
	// ActionNoteWithoutNotebook: the id is a database note that is linked to
	// no notebook.
	ActionNoteWithoutNotebook Code = "ACT-101"
	// ActionNoDatabase: the id is in none of this server instance's quiz
	// sessions and the server has no database to look it up in.
	ActionNoDatabase Code = "ACT-102"
	// ActionUnknownID: the id is in none of this instance's quiz sessions, is
	// not a database note, and matches no grammar mistake or Relearn card —
	// usually a quiz session that ended (e.g. the server restarted).
	ActionUnknownID Code = "ACT-103"
)

// SAV — a submitted quiz answer was not graded and not saved.
const (
	// SaveSessionGone: the answer's id is a quiz-session id that this server
	// instance no longer holds (it restarted, or the request reached another
	// instance).
	SaveSessionGone Code = "SAV-201"
	// SaveNoDatabase: the server has no note database to look the answer's
	// note up in.
	SaveNoDatabase Code = "SAV-202"
	// SaveNoteLookupFailed: looking the answer's note up in the database
	// failed.
	SaveNoteLookupFailed Code = "SAV-203"
	// SaveNoteMissing: the answer's note id is not in the database.
	SaveNoteMissing Code = "SAV-204"
	// SaveNoNotebook: the note belongs to no notebook, so there is nowhere to
	// save the answer.
	SaveNoNotebook Code = "SAV-205"
	// SaveNoSenseID: the note has no sense id, so its quiz card can't be found.
	SaveNoSenseID Code = "SAV-206"
	// SaveNotebookLoadFailed: loading the note's notebooks (their quiz cards)
	// failed.
	SaveNotebookLoadFailed Code = "SAV-207"
	// SaveNotAQuizCard: none of the notebook's quiz cards carries the note's
	// sense id (it may be grouped under another word, or no longer in the
	// notebook).
	SaveNotAQuizCard Code = "SAV-208"
	// SaveJournalsLoadFailed: loading the journals to find a grammar blank
	// failed.
	SaveJournalsLoadFailed Code = "SAV-209"
	// SaveGrammarMistakeGone: the grammar blank is no longer among the
	// journals' due grammar mistakes (the entry changed, or the session ended).
	SaveGrammarMistakeGone Code = "SAV-210"
)

// RLN — a Relearn answer couldn't be checked (Relearn saves nothing).
const (
	// RelearnPoolLoadFailed: loading the recently missed words failed.
	RelearnPoolLoadFailed Code = "RLN-101"
	// RelearnCardGone: the card is no longer among the recently missed words
	// (answered correctly since, or the session ended).
	RelearnCardGone Code = "RLN-102"
)

const (
	hintRestartQuiz    = "This quiz session has expired — start the quiz again."
	hintRestartRelearn = "This Relearn session has expired — start Relearn again."
)

// hints is what the learner can do about a failure, shown before its code (see
// Message). Only codes the learner can act on have one.
var hints = map[Code]string{
	OverrideNotLatest:      "Only the latest answer to a word can be changed.",
	ActionUnknownID:        hintRestartQuiz,
	SaveSessionGone:        hintRestartQuiz,
	SaveGrammarMistakeGone: hintRestartQuiz,
	RelearnCardGone:        hintRestartRelearn,
}
