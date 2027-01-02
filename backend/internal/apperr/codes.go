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
	// RelearnRootFamilyGone: none of the root families of a submitted Relearn
	// round is still among the recently missed root families (answered
	// correctly in the Roots quiz since, excluded, or aged out of the window).
	RelearnRootFamilyGone Code = "RLN-103"
	// RelearnWindowInvalid: the requested look-back is negative or longer
	// than the maximum Relearn window.
	RelearnWindowInvalid Code = "RLN-104"
	// RelearnRootFamilyUndrillable: a Relearn root family answered wrong can
	// no longer be given a round to retry (nothing left to sort it against,
	// e.g. the notebooks changed during the session).
	RelearnRootFamilyUndrillable Code = "RLN-105"
)

// RFQ — the Root Family quiz couldn't start, check, save, exclude or resume a
// root family.
const (
	// RootFamilyFailed is an unexpected failure with no more specific code.
	RootFamilyFailed Code = "RFQ-100"
	// RootFamilySaveFailed: writing a round's per-family results to the
	// database failed; nothing was saved.
	RootFamilySaveFailed Code = "RFQ-101"
	// RootFamilySaveIncomplete: the database wrote fewer result rows than the
	// round has families; the write was rolled back, nothing was saved.
	RootFamilySaveIncomplete Code = "RFQ-102"
	// RootFamilyNotFound: a root family the request names (a round's family,
	// or the family to exclude / resume) is no longer in the notebook — the
	// notebook changed after the round started, or the request is stale.
	RootFamilyNotFound Code = "RFQ-103"
	// RootFamilyWordNotInRound: a submitted word is neither a member of one of
	// the round's families nor one of their look-alikes.
	RootFamilyWordNotInRound Code = "RFQ-104"
	// RootFamilyInvalidSubmission: the submitted sort is malformed — a word is
	// placed twice, a family of the round has no word in the submission, or
	// there are more groups than families.
	RootFamilyInvalidSubmission Code = "RFQ-105"
	// RootFamilyContentLoadFailed: loading the notebooks (etymology origins,
	// definitions) failed.
	RootFamilyContentLoadFailed Code = "RFQ-106"
	// RootFamilyInvalidLookAlike: an etymology origin lists a look_alikes
	// word that is a member of that origin's own family, or has no word.
	RootFamilyInvalidLookAlike Code = "RFQ-107"
	// RootFamilyGradeFailed: grading the typed root meanings failed.
	RootFamilyGradeFailed Code = "RFQ-108"
	// RootFamilyScheduleLoadFailed: reading the families' review history or
	// exclusions failed.
	RootFamilyScheduleLoadFailed Code = "RFQ-109"
	// RootFamilyNotExcluded: Resume was asked for a family that is not
	// excluded, so nothing changed.
	RootFamilyNotExcluded Code = "RFQ-110"
	// RootFamilyExcludeFailed: writing or clearing a family's exclusion failed.
	RootFamilyExcludeFailed Code = "RFQ-111"
	// RootFamilyNoDatabase: the server has no database to keep the quiz's
	// schedule in.
	RootFamilyNoDatabase Code = "RFQ-112"
	// RootFamilyNotebookNotFound: a requested notebook is not an etymology
	// notebook the learner can see.
	RootFamilyNotebookNotFound Code = "RFQ-113"
	// RootFamilyAttemptNotFound: a Mark as correct / incorrect or Undo names a
	// saved result (attempt id) that doesn't exist or isn't the learner's.
	RootFamilyAttemptNotFound Code = "RFQ-114"
	// RootFamilyAttemptNotLatest: the result to mark or undo is not the
	// newest of its root family's series (the family was answered again).
	RootFamilyAttemptNotLatest Code = "RFQ-115"
	// RootFamilyOverrideFailed: writing a marked or restored result failed;
	// nothing changed.
	RootFamilyOverrideFailed Code = "RFQ-116"
	// RootFamilyUndoInvalid: an Undo carries original values no saved result
	// can have (an unknown status, a quality outside 0–5, a negative interval).
	RootFamilyUndoInvalid Code = "RFQ-117"
	// RootFamilyTargetMismatch: a submitted round's targets (the families it
	// grades and saves) are not all families of the round that are still due
	// — the round is out of date (e.g. answered already); nothing is saved.
	RootFamilyTargetMismatch Code = "RFQ-118"
	// RootFamilyServerOutdated: raised by the web app, never the server — a
	// Roots round came back without targets, so the server predates them and
	// would neither save nor report the session's roots correctly.
	RootFamilyServerOutdated Code = "RFQ-119"
	// RootFamilyInvalidPage: a list of excluded root families was asked with
	// a page size or offset out of range.
	RootFamilyInvalidPage Code = "RFQ-120"
)

// PRN — a root's pronunciation couldn't be played.
const (
	// PronunciationFailed is an unexpected failure with no more specific code.
	PronunciationFailed Code = "PRN-100"
	// PronunciationNoKey: the root has no stored pronunciation yet and the
	// learner has no LLM API key to generate it with.
	PronunciationNoKey Code = "PRN-101"
	// PronunciationGenerationFailed: the learner's LLM provider failed to
	// generate the audio (an outage, a rate limit, a malformed response).
	PronunciationGenerationFailed Code = "PRN-102"
	// PronunciationInvalidRequest: the language or text is empty or too long.
	PronunciationInvalidRequest Code = "PRN-103"
	// PronunciationStorageFailed: reading or storing the shared audio in the
	// database failed.
	PronunciationStorageFailed Code = "PRN-104"
	// PronunciationKeyNoCredits: the provider says the learner's API key has no
	// remaining credits.
	PronunciationKeyNoCredits Code = "PRN-105"
	// PronunciationKeyInvalid: the provider rejected the learner's API key.
	PronunciationKeyInvalid Code = "PRN-106"
	// PronunciationPlaybackFailed: raised by the web app, never the server —
	// the browser got the audio but couldn't play it.
	PronunciationPlaybackFailed Code = "PRN-107"
)

// SNT — Word → Sentence couldn't start, or couldn't check or save sentences.
const (
	// SentenceLoadFailed: loading the words due in Word → Sentence (the
	// notebooks or their learning history) failed.
	SentenceLoadFailed Code = "SNT-101"
	// SentenceGradeFailed: the learner's LLM provider failed to grade the
	// sentences (an outage, a timeout, a response that couldn't be read).
	SentenceGradeFailed Code = "SNT-102"
	// SentenceNoKey: the learner has no LLM API key to grade sentences with.
	SentenceNoKey Code = "SNT-103"
	// SentenceKeyNoCredits: the provider says the learner's API key has no
	// remaining credits.
	SentenceKeyNoCredits Code = "SNT-104"
	// SentenceKeyInvalid: the provider rejected the learner's API key.
	SentenceKeyInvalid Code = "SNT-105"
	// SentenceSaveFailed: a graded sentence couldn't be saved to the learning
	// history.
	SentenceSaveFailed Code = "SNT-106"
	// SentenceNotebookNotFound: a requested notebook doesn't exist or isn't
	// one the learner can see.
	SentenceNotebookNotFound Code = "SNT-107"
)

// PSH — `langner notebooks push` couldn't compare, refused, or couldn't store
// the bundle.
const (
	// PushContentCheckFailed: checking whether the stored notebook already
	// holds the pushed bundle failed.
	PushContentCheckFailed Code = "PSH-101"
	// PushCompareFailed: loading the stored content, or comparing it with the
	// pushed bundle, failed; nothing was written.
	PushCompareFailed Code = "PSH-102"
	// PushFamiliesMissing: the bundle omits families the stored notebook has
	// (e.g. only etymology/ pushed to a definitions + etymology notebook), and
	// the push did not ask to drop them (--replace-families); nothing was
	// written.
	PushFamiliesMissing Code = "PSH-103"
	// PushDeclaredIDMismatch: with --id X, the bundle's index.yml declares
	// another notebook the caller owns, and the push did not pass --force-id;
	// nothing was written.
	PushDeclaredIDMismatch Code = "PSH-104"
	// PushStoreFailed: storing the notebook's content, or removing the word
	// links its content no longer has, failed; nothing was written.
	PushStoreFailed Code = "PSH-105"
)

// NBV — a notebook's visibility (public / private) couldn't be changed.
const (
	// NotebookVisibilityFailed: an unexpected failure (no database, a
	// database error) while changing a notebook's visibility.
	NotebookVisibilityFailed Code = "NBV-100"
	// NotebookVisibilityNotOwner: the notebook exists but the caller doesn't
	// own it.
	NotebookVisibilityNotOwner Code = "NBV-101"
	// NotebookVisibilityNotFound: no notebook has the given id.
	NotebookVisibilityNotFound Code = "NBV-102"
	// NotebookVisibilityInvalid: the visibility is neither "public" nor
	// "private", or the notebook id is empty.
	NotebookVisibilityInvalid Code = "NBV-103"
)

// NBT — a notebook's ownership couldn't be transferred, or a transfer request
// couldn't be answered or withdrawn. Nothing changes when any of these is
// returned.
const (
	// NotebookTransferFailed: an unexpected failure (no database, a database
	// error).
	NotebookTransferFailed Code = "NBT-100"
	// NotebookTransferNotOwner: the notebook exists but the caller doesn't own
	// it.
	NotebookTransferNotOwner Code = "NBT-101"
	// NotebookTransferNotFound: no notebook has the given id.
	NotebookTransferNotFound Code = "NBT-102"
	// NotebookTransferInvalid: the notebook id is empty, or the request names
	// both or neither of a username and the admin.
	NotebookTransferInvalid Code = "NBT-103"
	// NotebookTransferUnknownUser: no account has the given username.
	NotebookTransferUnknownUser Code = "NBT-104"
	// NotebookTransferToSelf: the new owner would be the current owner.
	NotebookTransferToSelf Code = "NBT-105"
	// NotebookTransferNoAdmin: the notebook was handed to the admin, but no
	// account is the admin.
	NotebookTransferNoAdmin Code = "NBT-106"
	// NotebookTransferNoRequest: the caller has no pending request for the
	// notebook to accept, decline or cancel.
	NotebookTransferNoRequest Code = "NBT-107"
	// NotebookTransferStale: the request's sender no longer owns the notebook,
	// so the request was dropped.
	NotebookTransferStale Code = "NBT-108"
)

// ACC — the account couldn't be deleted. Nothing is deleted when any of these
// is returned.
const (
	// AccountDeleteFailed: an unexpected failure (no database, a database
	// error) while deleting the account.
	AccountDeleteFailed Code = "ACC-100"
	// AccountDeleteConfirmMismatch: the username typed to confirm isn't the
	// account's username.
	AccountDeleteConfirmMismatch Code = "ACC-101"
	// AccountDeletePublishedNotebooks: the account owns published notebooks
	// that other learners have studied. They must be handed to a new owner
	// first (NBT transfers); published notebooks nobody else studied are
	// deleted with the account.
	AccountDeletePublishedNotebooks Code = "ACC-102"
)

const (
	hintRestartQuiz       = "This quiz session has expired — start the quiz again."
	hintRestartRelearn    = "This Relearn session has expired — start Relearn again."
	hintRestartRootFamily = "The notebook changed since this round started — start the quiz again."
)

// hints is what the learner can do about a failure, shown before its code (see
// Message). Only codes the learner can act on have one.
var hints = map[Code]string{
	AccountDeleteConfirmMismatch:    "Type your username exactly as shown.",
	AccountDeletePublishedNotebooks: "Other learners study them, so hand each to a new owner first: `langner notebooks transfer <id> <username>` (they accept it) or `langner notebooks transfer <id> --admin`.",
	NotebookTransferUnknownUser:     "Check the username; it is shown in that user's Settings.",
	NotebookTransferNoAdmin:         "No account is the admin yet — hand it to a user instead.",
	NotebookTransferNoRequest:       "It may have been accepted, declined or withdrawn already.",
	NotebookTransferStale:           "Its owner changed since it was sent.",
	OverrideNotLatest:               "Only the latest answer to a word can be changed.",
	ActionUnknownID:                 hintRestartQuiz,
	SaveSessionGone:                 hintRestartQuiz,
	SaveGrammarMistakeGone:          hintRestartQuiz,
	RelearnCardGone:                 hintRestartRelearn,
	RelearnRootFamilyGone:           hintRestartRelearn,
	RelearnRootFamilyUndrillable:    hintRestartRelearn,
	RootFamilyNotFound:              hintRestartRootFamily,
	RootFamilyWordNotInRound:        hintRestartRootFamily,
	RootFamilyTargetMismatch:        "This round is out of date — start the quiz again.",
	RootFamilyInvalidLookAlike:      "A look-alike word in your etymology notebook is also a member of its root family; remove it from look_alikes.",
	PronunciationNoKey:              "It hasn't been generated yet — add an API key in Settings to generate it.",
	PronunciationGenerationFailed:   "Generating it failed — try again in a moment.",
	PronunciationKeyNoCredits:       "Your API key has no remaining credits — update it in Settings.",
	PronunciationKeyInvalid:         "Your API key was rejected — update it in Settings.",
	SentenceGradeFailed:             "Checking them failed — try again in a moment.",
	SentenceNoKey:                   "Add an LLM API key in Settings to grade answers.",
	SentenceKeyNoCredits:            "Your API key has no remaining credits — update it in Settings.",
	SentenceKeyInvalid:              "Your API key was rejected — update it in Settings.",
	NotebookVisibilityNotOwner:      "Only the notebook's owner can change who sees it.",
	NotebookVisibilityNotFound:      "No notebook has this id — find yours with langner notebooks list.",
	NotebookVisibilityInvalid:       "Choose public or private.",
}
