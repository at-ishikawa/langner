import { create } from "zustand";
import type { SessionStep } from "@/lib/sessionMix";
import type { AttributionInfo } from "@/components/Attribution";

// ResultQuizType is the quiz type one answer is graded and logged under.
export type ResultQuizType = "standard" | "reverse" | "freeform" | "sentence";
// QuizType is the session kind; "combined" asks Standard and Reverse cards in
// one session, each answer keeping its own ResultQuizType. A Notebook words
// session asks its Word → Sentence cards (sentenceFlashcards) whatever its kind.
export type QuizType = ResultQuizType | "combined";

export interface WordDetail {
  origin?: string;
  pronunciation?: string;
  partOfSpeech?: string;
  synonyms?: string[];
  antonyms?: string[];
  memo?: string;
  // note is the word's own definition note (e.g. a "Link: …" sentence), as written.
  note?: string;
  // fieldSources is where the word's fields (meaning, origin, …) came from;
  // only in an answer's response.
  fieldSources?: { [field: string]: AttributionInfo };
  originParts?: {
    origin: string;
    type: string;
    language: string;
    meaning: string;
    forms?: { form: string; role: string; note?: string }[];
    fromForm?: string;
    // fieldSources["meaning"] is where the origin's meaning came from.
    fieldSources?: { [field: string]: AttributionInfo };
  }[];
}

export interface Example {
  text: string;
  speaker: string;
  // highlight is the exact surface word/phrase to bold in this sentence
  // (e.g. "went" for lemma "go"). Empty falls back to the auto whole-word
  // lemma rule in highlightExpression.
  highlight?: string;
  // source is where the sentence came from (unset for the author's own); shown
  // only once the answer is revealed.
  source?: AttributionInfo;
}

export interface Flashcard {
  noteId: bigint;
  entry: string;
  originalEntry: string;
  examples: Example[];
  // notebookName is the id of the notebook this card was loaded from, echoed
  // on submit so a word shared across notebooks (one sense_id) resolves its
  // feedback card to the originating notebook.
  notebookName: string;
  // Definitions-concept context. Empty conceptHead means the card is a
  // standalone vocabulary entry; non-empty means it represents a multi-
  // member concept whose member list is conceptMembers and umbrella
  // meaning is conceptMeaning.
  conceptHead?: string;
  conceptMembers?: string[];
  conceptMeaning?: string;
}

export interface ReverseFlashcard {
  noteId: bigint;
  meaning: string;
  contexts: { context: string; maskedContext: string }[];
  notebookName: string;
  storyTitle: string;
  sceneTitle: string;
  conceptHead?: string;
  conceptMembers?: string[];
  conceptMeaning?: string;
}

// SentenceFlashcard is one Word → Sentence prompt: the word and its meaning;
// examples are the notebook's model sentences, shown in feedback.
export interface SentenceFlashcard {
  noteId: bigint;
  entry: string;
  originalEntry: string;
  meaning: string;
  examples: Example[];
  notebookName: string;
  conceptHead?: string;
  conceptMembers?: string[];
}

export interface OriginalValues {
  quality: number;
  status: string;
  intervalDays: number;
}

export interface QuizResult {
  // notebookName is the id of the notebook the card was loaded from; the
  // feedback's Sources list links to its page.
  notebookName?: string;
  noteId: bigint;
  entry: string;
  answer: string;
  correct: boolean;
  meaning: string;
  reason: string;
  contexts?: string[];
  // contextSources[i] is where contexts[i] came from (unset for the author's own).
  contextSources?: (AttributionInfo | undefined)[];
  wordDetail?: WordDetail;
  nextReviewDate?: string;
  learnedAt?: string;
  // attemptId is the id of the attempt this answer saved, from the submit
  // response. Mark as correct / incorrect and Undo send it back so the server
  // rewrites exactly that attempt. Unset when nothing was saved.
  attemptId?: bigint;
  senseId?: string;
  isOverridden?: boolean;
  isSkipped?: boolean;
  originalValues?: OriginalValues;
  images?: string[];
  // saveError is set when the server could not save this answer: its message
  // (plain words and an error code).
  // Such a result was not graded, so it is neither correct nor incorrect.
  saveError?: string;
}

export interface ReverseQuizResult {
  // notebookName is the id of the notebook the card was loaded from; the
  // feedback's Sources list links to its page.
  notebookName?: string;
  noteId: bigint;
  answer: string;
  correct: boolean;
  expression: string;
  meaning: string;
  reason: string;
  contexts?: string[];
  wordDetail?: WordDetail;
  nextReviewDate?: string;
  learnedAt?: string;
  // attemptId is the id of the attempt this answer saved, from the submit
  // response. Mark as correct / incorrect and Undo send it back so the server
  // rewrites exactly that attempt. Unset when nothing was saved.
  attemptId?: bigint;
  senseId?: string;
  isOverridden?: boolean;
  isSkipped?: boolean;
  originalValues?: OriginalValues;
  images?: string[];
  // saveError — see QuizResult.saveError.
  saveError?: string;
}

// SentenceResult is one graded Word → Sentence answer. correct is the usage
// verdict; correctedSentence and grammarNote are the grammar corrections, which
// never decide it. answer is the learner's sentence ("" for Don't know).
export interface SentenceResult {
  // notebookName is the id of the notebook the card was loaded from; the
  // feedback's Sources list links to its page.
  notebookName?: string;
  noteId: bigint;
  entry: string;
  originalEntry: string;
  meaning: string;
  answer: string;
  correct: boolean;
  reason: string;
  correctedSentence: string;
  grammarNote: string;
  examples: Example[];
  wordDetail?: WordDetail;
  nextReviewDate?: string;
  learnedAt?: string;
  attemptId?: bigint;
  senseId?: string;
  isOverridden?: boolean;
  // isSkipped is "excluded from Word → Sentence" (Exclude), never Don't know.
  isSkipped?: boolean;
  originalValues?: OriginalValues;
  // saveError — see QuizResult.saveError.
  saveError?: string;
}

export interface FreeformResult {
  word: string;
  answer: string;
  correct: boolean;
  meaning: string;
  reason: string;
  notebookName: string;
  contexts?: string[];
  wordDetail?: WordDetail;
  nextReviewDate?: string;
  learnedAt?: string;
  // attemptId is the id of the attempt this answer saved, from the submit
  // response. Mark as correct / incorrect and Undo send it back so the server
  // rewrites exactly that attempt. Unset when nothing was saved.
  attemptId?: bigint;
  senseId?: string;
  // noteId is required for per-result override/undo/skip on the
  // complete page and on the batch feedback that freeform now uses.
  // The freeform RPC returns it when the typed word matches a card.
  noteId?: bigint;
  isOverridden?: boolean;
  isSkipped?: boolean;
  originalValues?: OriginalValues;
  images?: string[];
}

interface QuizState {
  quizType: QuizType;
  flashcards: Flashcard[];
  reverseFlashcards: ReverseFlashcard[];
  sentenceFlashcards: SentenceFlashcard[];
  currentIndex: number;
  results: QuizResult[];
  reverseResults: ReverseQuizResult[];
  freeformResults: FreeformResult[];
  sentenceResults: SentenceResult[];
  wordCount: number;
  freeformExpressions: string[];
  freeformNextReviewDates: Record<string, string>;
  feedbackInterval: number;
  // sessionPlan is the order of a Notebook words session's cards and Roots
  // rounds (see lib/sessionMix). Empty means the unmixed block order.
  sessionPlan: SessionStep[];
  setSessionPlan: (plan: SessionStep[]) => void;
  setFeedbackInterval: (n: number) => void;
  setQuizType: (type: QuizType) => void;
  setFlashcards: (flashcards: Flashcard[]) => void;
  setReverseFlashcards: (flashcards: ReverseFlashcard[]) => void;
  setSentenceFlashcards: (flashcards: SentenceFlashcard[]) => void;
  setWordCount: (count: number) => void;
  setFreeformExpressions: (expressions: string[]) => void;
  setFreeformNextReviewDates: (dates: Record<string, string>) => void;
  recordFreeformAnswered: (word: string, nextReviewDate: string) => void;
  submitResult: (result: QuizResult) => void;
  submitReverseResult: (result: ReverseQuizResult) => void;
  submitFreeformResult: (result: FreeformResult) => void;
  submitSentenceResult: (result: SentenceResult) => void;
  nextCard: () => void;
  reset: () => void;
  overrideResult: (index: number, quizType: ResultQuizType, nextReviewDate: string, originalValues: OriginalValues) => void;
  undoOverrideResult: (index: number, quizType: ResultQuizType, correct: boolean, nextReviewDate: string) => void;
  skipResult: (index: number, quizType: ResultQuizType) => void;
  resumeResult: (index: number, quizType: ResultQuizType) => void;
  updateResultReviewDate: (index: number, quizType: ResultQuizType, newDate: string) => void;
}

const initialState = {
  quizType: "standard" as QuizType,
  flashcards: [] as Flashcard[],
  reverseFlashcards: [] as ReverseFlashcard[],
  sentenceFlashcards: [] as SentenceFlashcard[],
  currentIndex: 0,
  results: [] as QuizResult[],
  reverseResults: [] as ReverseQuizResult[],
  freeformResults: [] as FreeformResult[],
  sentenceResults: [] as SentenceResult[],
  wordCount: 0,
  freeformExpressions: [] as string[],
  freeformNextReviewDates: {} as Record<string, string>,
  feedbackInterval: 10,
  sessionPlan: [] as SessionStep[],
};

function updateArrayItem<T>(arr: T[], index: number, patch: Partial<T>): T[] {
  return arr.map((item, i) => (i === index ? { ...item, ...patch } : item));
}

// resultLists names the store list that holds each quiz type's results.
const resultLists = {
  standard: "results",
  reverse: "reverseResults",
  freeform: "freeformResults",
  sentence: "sentenceResults",
} as const satisfies Record<ResultQuizType, keyof QuizState>;

type ResultPatch = Partial<QuizResult & ReverseQuizResult & FreeformResult & SentenceResult>;

// patchResult applies patch (or patch computed from the current result) to
// result index of quizType's list.
function patchResult(
  state: QuizState,
  quizType: ResultQuizType,
  index: number,
  patch: ResultPatch | ((current: { correct: boolean }) => ResultPatch),
): Partial<QuizState> {
  const key = resultLists[quizType];
  const list = state[key] as { correct: boolean }[];
  const p = typeof patch === "function" ? patch(list[index]) : patch;
  return { [key]: updateArrayItem(list, index, p) } as Partial<QuizState>;
}

export const useQuizStore = create<QuizState>((set) => ({
  ...initialState,
  setFeedbackInterval: (feedbackInterval) => set({ feedbackInterval }),
  setSessionPlan: (sessionPlan) => set({ sessionPlan }),
  setQuizType: (quizType) => set({ quizType }),
  setFlashcards: (flashcards) => set({ flashcards }),
  setReverseFlashcards: (reverseFlashcards) => set({ reverseFlashcards }),
  setSentenceFlashcards: (sentenceFlashcards) => set({ sentenceFlashcards }),
  setWordCount: (wordCount) => set({ wordCount }),
  setFreeformExpressions: (freeformExpressions) => set({ freeformExpressions }),
  setFreeformNextReviewDates: (freeformNextReviewDates) => set({ freeformNextReviewDates }),
  recordFreeformAnswered: (word, nextReviewDate) =>
    set((state) => ({
      freeformNextReviewDates: {
        ...state.freeformNextReviewDates,
        [word.trim().toLowerCase()]: nextReviewDate || new Date(Date.now() + 24 * 60 * 60 * 1000).toISOString(),
      },
    })),
  submitResult: (result) =>
    set((state) => ({ results: [...state.results, result] })),
  submitReverseResult: (result) =>
    set((state) => ({ reverseResults: [...state.reverseResults, result] })),
  submitFreeformResult: (result) =>
    set((state) => ({ freeformResults: [...state.freeformResults, result] })),
  submitSentenceResult: (result) =>
    set((state) => ({ sentenceResults: [...state.sentenceResults, result] })),
  nextCard: () =>
    set((state) => ({ currentIndex: state.currentIndex + 1 })),
  reset: () => set(initialState),

  overrideResult: (index, quizType, nextReviewDate, originalValues) =>
    set((state) =>
      patchResult(state, quizType, index, (current) => ({
        correct: !current.correct,
        isOverridden: true,
        nextReviewDate,
        originalValues,
      })),
    ),

  undoOverrideResult: (index, quizType, correct, nextReviewDate) =>
    set((state) =>
      patchResult(state, quizType, index, { correct, isOverridden: false, nextReviewDate, originalValues: undefined }),
    ),

  skipResult: (index, quizType) =>
    set((state) => patchResult(state, quizType, index, { isSkipped: true })),

  resumeResult: (index, quizType) =>
    set((state) => patchResult(state, quizType, index, { isSkipped: false })),

  updateResultReviewDate: (index, quizType, newDate) =>
    set((state) => patchResult(state, quizType, index, { nextReviewDate: newDate })),
}));
