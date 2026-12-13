import { create } from "zustand";
import type { SessionStep } from "@/lib/sessionMix";

// ResultQuizType is the quiz type one answer is graded and logged under.
export type ResultQuizType = "standard" | "reverse" | "freeform";
// QuizType is the session kind; "combined" asks Standard and Reverse cards in
// one session, each answer keeping its own ResultQuizType.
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
  originParts?: {
    origin: string;
    type: string;
    language: string;
    meaning: string;
    forms?: { form: string; role: string; note?: string }[];
    fromForm?: string;
  }[];
}

interface Example {
  text: string;
  speaker: string;
  // highlight is the exact surface word/phrase to bold in this sentence
  // (e.g. "went" for lemma "go"). Empty falls back to the auto whole-word
  // lemma rule in highlightExpression.
  highlight?: string;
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

export interface OriginalValues {
  quality: number;
  status: string;
  intervalDays: number;
}

export interface QuizResult {
  noteId: bigint;
  entry: string;
  answer: string;
  correct: boolean;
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
  // saveError is set when the server could not save this answer: its message
  // (plain words and an error code).
  // Such a result was not graded, so it is neither correct nor incorrect.
  saveError?: string;
}

export interface ReverseQuizResult {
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
  currentIndex: number;
  results: QuizResult[];
  reverseResults: ReverseQuizResult[];
  freeformResults: FreeformResult[];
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
  setWordCount: (count: number) => void;
  setFreeformExpressions: (expressions: string[]) => void;
  setFreeformNextReviewDates: (dates: Record<string, string>) => void;
  recordFreeformAnswered: (word: string, nextReviewDate: string) => void;
  submitResult: (result: QuizResult) => void;
  submitReverseResult: (result: ReverseQuizResult) => void;
  submitFreeformResult: (result: FreeformResult) => void;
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
  currentIndex: 0,
  results: [] as QuizResult[],
  reverseResults: [] as ReverseQuizResult[],
  freeformResults: [] as FreeformResult[],
  wordCount: 0,
  freeformExpressions: [] as string[],
  freeformNextReviewDates: {} as Record<string, string>,
  feedbackInterval: 10,
  sessionPlan: [] as SessionStep[],
};

function updateArrayItem<T>(arr: T[], index: number, patch: Partial<T>): T[] {
  return arr.map((item, i) => (i === index ? { ...item, ...patch } : item));
}

export const useQuizStore = create<QuizState>((set) => ({
  ...initialState,
  setFeedbackInterval: (feedbackInterval) => set({ feedbackInterval }),
  setSessionPlan: (sessionPlan) => set({ sessionPlan }),
  setQuizType: (quizType) => set({ quizType }),
  setFlashcards: (flashcards) => set({ flashcards }),
  setReverseFlashcards: (reverseFlashcards) => set({ reverseFlashcards }),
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
  nextCard: () =>
    set((state) => ({ currentIndex: state.currentIndex + 1 })),
  reset: () => set(initialState),

  overrideResult: (index, quizType, nextReviewDate, originalValues) =>
    set((state) => {
      if (quizType === "standard") {
        return { results: updateArrayItem(state.results, index, { correct: !state.results[index].correct, isOverridden: true, nextReviewDate, originalValues }) };
      }
      if (quizType === "reverse") {
        return { reverseResults: updateArrayItem(state.reverseResults, index, { correct: !state.reverseResults[index].correct, isOverridden: true, nextReviewDate, originalValues }) };
      }
      return { freeformResults: updateArrayItem(state.freeformResults, index, { correct: !state.freeformResults[index].correct, isOverridden: true, nextReviewDate, originalValues }) };
    }),

  undoOverrideResult: (index, quizType, correct, nextReviewDate) =>
    set((state) => {
      if (quizType === "standard") {
        return { results: updateArrayItem(state.results, index, { correct, isOverridden: false, nextReviewDate, originalValues: undefined }) };
      }
      if (quizType === "reverse") {
        return { reverseResults: updateArrayItem(state.reverseResults, index, { correct, isOverridden: false, nextReviewDate, originalValues: undefined }) };
      }
      return { freeformResults: updateArrayItem(state.freeformResults, index, { correct, isOverridden: false, nextReviewDate, originalValues: undefined }) };
    }),

  skipResult: (index, quizType) =>
    set((state) => {
      if (quizType === "standard") {
        return { results: updateArrayItem(state.results, index, { isSkipped: true }) };
      }
      if (quizType === "reverse") {
        return { reverseResults: updateArrayItem(state.reverseResults, index, { isSkipped: true }) };
      }
      return { freeformResults: updateArrayItem(state.freeformResults, index, { isSkipped: true }) };
    }),

  resumeResult: (index, quizType) =>
    set((state) => {
      if (quizType === "standard") {
        return { results: updateArrayItem(state.results, index, { isSkipped: false }) };
      }
      if (quizType === "reverse") {
        return { reverseResults: updateArrayItem(state.reverseResults, index, { isSkipped: false }) };
      }
      return { freeformResults: updateArrayItem(state.freeformResults, index, { isSkipped: false }) };
    }),

  updateResultReviewDate: (index, quizType, newDate) =>
    set((state) => {
      if (quizType === "standard") {
        return { results: updateArrayItem(state.results, index, { nextReviewDate: newDate }) };
      }
      if (quizType === "reverse") {
        return { reverseResults: updateArrayItem(state.reverseResults, index, { nextReviewDate: newDate }) };
      }
      return { freeformResults: updateArrayItem(state.freeformResults, index, { nextReviewDate: newDate }) };
    }),

}));
