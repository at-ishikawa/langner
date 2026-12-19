import { describe, it, expect, beforeEach } from "vitest";
import { useQuizStore } from "./quizStore";
import type { Flashcard, QuizResult, SentenceResult } from "./quizStore";

const mockFlashcards: Flashcard[] = [
  {
    noteId: BigInt(1),
    entry: "break the ice",
    originalEntry: "",
    examples: [{ text: "She told a joke to break the ice.", speaker: "Rachel" }],
    notebookName: "idioms",
  },
  {
    noteId: BigInt(2),
    entry: "lose one's temper",
    originalEntry: "",
    examples: [],
    notebookName: "idioms",
  },
];

const mockResult: QuizResult = {
  noteId: BigInt(1),
  entry: "break the ice",
  answer: "start a conversation",
  correct: true,
  meaning: "to initiate social interaction",
  reason: "The answer captures the core meaning",
};

describe("useQuizStore", () => {
  beforeEach(() => {
    useQuizStore.getState().reset();
  });

  it("has correct initial state", () => {
    const state = useQuizStore.getState();
    expect(state.flashcards).toEqual([]);
    expect(state.currentIndex).toBe(0);
    expect(state.results).toEqual([]);
    expect(state.feedbackInterval).toBe(10);
  });

  it("setFeedbackInterval updates feedbackInterval", () => {
    useQuizStore.getState().setFeedbackInterval(5);
    expect(useQuizStore.getState().feedbackInterval).toBe(5);
  });

  it("reset restores feedbackInterval to default", () => {
    useQuizStore.getState().setFeedbackInterval(3);
    useQuizStore.getState().reset();
    expect(useQuizStore.getState().feedbackInterval).toBe(10);
  });

  it("setFlashcards updates flashcards", () => {
    useQuizStore.getState().setFlashcards(mockFlashcards);
    expect(useQuizStore.getState().flashcards).toEqual(mockFlashcards);
  });

  it("submitResult appends result to results", () => {
    useQuizStore.getState().submitResult(mockResult);
    const state = useQuizStore.getState();
    expect(state.results).toHaveLength(1);
    expect(state.results[0]).toEqual(mockResult);
  });

  it("submitResult accumulates multiple results", () => {
    const secondResult: QuizResult = {
      ...mockResult,
      noteId: BigInt(2),
      entry: "lose one's temper",
      correct: false,
    };

    useQuizStore.getState().submitResult(mockResult);
    useQuizStore.getState().submitResult(secondResult);

    const state = useQuizStore.getState();
    expect(state.results).toHaveLength(2);
    expect(state.results[0].correct).toBe(true);
    expect(state.results[1].correct).toBe(false);
  });

  it("nextCard increments currentIndex", () => {
    useQuizStore.getState().nextCard();
    expect(useQuizStore.getState().currentIndex).toBe(1);

    useQuizStore.getState().nextCard();
    expect(useQuizStore.getState().currentIndex).toBe(2);
  });

  it("overrideResult flips correct and sets isOverridden", () => {
    useQuizStore.getState().submitResult(mockResult);

    useQuizStore.getState().overrideResult(0, "standard", "2027-06-20", {
      quality: 5,
      status: "understood",
      intervalDays: 10,
    });

    const state = useQuizStore.getState();
    expect(state.results[0].correct).toBe(false);
    expect(state.results[0].isOverridden).toBe(true);
    expect(state.results[0].nextReviewDate).toBe("2027-06-20");
    expect(state.results[0].originalValues).toEqual({
      quality: 5,
      status: "understood",
      intervalDays: 10,
    });
  });

  it("undoOverrideResult restores correct and clears isOverridden", () => {
    useQuizStore.getState().submitResult(mockResult);

    // First override
    useQuizStore.getState().overrideResult(0, "standard", "2027-06-20", {
      quality: 5,
      status: "understood",
      intervalDays: 10,
    });

    // Then undo
    useQuizStore.getState().undoOverrideResult(0, "standard", true, "2027-06-15");

    const state = useQuizStore.getState();
    expect(state.results[0].correct).toBe(true);
    expect(state.results[0].isOverridden).toBe(false);
    expect(state.results[0].nextReviewDate).toBe("2027-06-15");
    expect(state.results[0].originalValues).toBeUndefined();
  });

  it("skipResult sets isSkipped", () => {
    useQuizStore.getState().submitResult(mockResult);

    useQuizStore.getState().skipResult(0, "standard");

    const state = useQuizStore.getState();
    expect(state.results[0].isSkipped).toBe(true);
  });

  it("updateResultReviewDate updates nextReviewDate", () => {
    useQuizStore.getState().submitResult(mockResult);

    useQuizStore.getState().updateResultReviewDate(0, "standard", "2027-12-25");

    const state = useQuizStore.getState();
    expect(state.results[0].nextReviewDate).toBe("2027-12-25");
  });

  it("reset clears all fields to initial state", () => {
    useQuizStore.getState().setFlashcards(mockFlashcards);
    useQuizStore.getState().submitResult(mockResult);
    useQuizStore.getState().nextCard();

    useQuizStore.getState().reset();

    const state = useQuizStore.getState();
    expect(state.flashcards).toEqual([]);
    expect(state.currentIndex).toBe(0);
    expect(state.results).toEqual([]);
  });

  it("keeps Word → Sentence results in their own list and acts on them by quiz type", () => {
    const sentence: SentenceResult = {
      noteId: BigInt(1), entry: "break the ice", originalEntry: "", meaning: "to make people feel relaxed",
      answer: "I learned the word break the ice today.", correct: false, reason: "You talk about the idiom.",
      correctedSentence: "I learned the word break the ice today.", grammarNote: "", examples: [],
    };
    const store = useQuizStore.getState();
    store.submitResult(mockResult);
    store.submitSentenceResult(sentence);

    store.overrideResult(0, "sentence", "2027-01-01", { quality: 1, status: "misunderstood", intervalDays: 0 });
    let state = useQuizStore.getState();
    expect(state.sentenceResults[0]).toMatchObject({ correct: true, isOverridden: true, nextReviewDate: "2027-01-01" });
    expect(state.results[0].correct).toBe(true);
    expect(state.results[0].isOverridden).toBeUndefined();

    store.undoOverrideResult(0, "sentence", false, "");
    store.skipResult(0, "sentence");
    state = useQuizStore.getState();
    expect(state.sentenceResults[0]).toMatchObject({ correct: false, isOverridden: false, isSkipped: true });
    expect(state.results[0].isSkipped).toBeUndefined();

    store.reset();
    expect(useQuizStore.getState().sentenceResults).toEqual([]);
    expect(useQuizStore.getState().sentenceFlashcards).toEqual([]);
  });
});
