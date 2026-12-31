import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, waitFor, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import VocabularyQuizPage from "./page";
import SessionCompletePage from "../complete/page";
import * as client from "@/lib/client";
import { useQuizStore, type Flashcard, type ReverseFlashcard, type SentenceFlashcard } from "@/store/quizStore";
import { useRootFamilyStore } from "@/store/rootFamilyStore";

// The real messageForRpcError / messageForActionError / QuizType, a mocked RPC
// client: the page shows exactly what the app would for each server reply.
vi.mock("@/lib/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/client")>()),
  quizClient: {
    batchSubmitAnswers: vi.fn(),
    batchSubmitReverseAnswers: vi.fn(),
    batchSubmitSentenceAnswers: vi.fn(),
    overrideAnswer: vi.fn(),
    undoOverrideAnswer: vi.fn(),
    skipWord: vi.fn(),
    resumeWord: vi.fn(),
    submitRootFamilyRound: vi.fn(),
    submitRelearnRootFamilyRound: vi.fn(),
    overrideRootFamilyMeaning: vi.fn(),
    undoRootFamilyOverride: vi.fn(),
    excludeRootFamily: vi.fn(),
    resumeRootFamily: vi.fn(),
  },
}));

const pushMock = vi.fn();
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: pushMock }),
}));

const quizClient = vi.mocked(client.quizClient);

// The two halves of a combined session number id-less cards from the same base,
// so a Standard and a Reverse card can share a note id. Each answer must still
// reach its own RPC and its own quiz type.
const SHARED_ID = BigInt(1001);

function standardCard(noteId: bigint, entry: string): Flashcard {
  return {
    noteId,
    entry,
    originalEntry: "",
    notebookName: "idioms",
    examples: [{ text: `They tried to ${entry}.`, speaker: "" }],
  };
}

function reverseCard(noteId: bigint, meaning: string, masked: string): ReverseFlashcard {
  return {
    noteId,
    meaning,
    contexts: [{ context: "", maskedContext: masked }],
    notebookName: "idioms",
    storyTitle: "",
    sceneTitle: "",
  };
}

function standardResponse(meaning: string, overrides: Record<string, unknown> = {}) {
  return {
    correct: true, meaning, reason: "", learnedAt: "2026-12-01", nextReviewDate: "", senseId: "", images: [],
    error: "", attemptId: BigInt(0), ...overrides,
  };
}

function reverseResponse(expression: string, meaning: string, overrides: Record<string, unknown> = {}) {
  return {
    correct: true, expression, meaning, reason: "", contexts: [], classification: "same_word",
    learnedAt: "2026-12-01", nextReviewDate: "", senseId: "", images: [], error: "", attemptId: BigInt(0), ...overrides,
  };
}

// notSaved is a batch response for an answer the server could not save: no
// card, no attempt, just the message with its error code.
function notSaved(message: string) {
  return {
    correct: false, meaning: "", expression: "", reason: "", contexts: [], classification: "",
    learnedAt: "", nextReviewDate: "", senseId: "", images: [], error: message, attemptId: BigInt(0),
  };
}

const notSavedMessage = "This answer wasn't saved. This quiz session has expired — start the quiz again. (Error SAV-201)";

const overrideReply = (over: Record<string, unknown> = {}) =>
  ({
    nextReviewDate: "2026-12-02", originalQuality: 4, originalStatus: "understood", originalIntervalDays: 1, ...over,
  }) as unknown as Awaited<ReturnType<typeof quizClient.overrideAnswer>>;

// sectionOf is the results section under a heading (Not saved / Incorrect /
// Correct).
const sectionOf = async (name: string) =>
  (await screen.findByRole("heading", { name })).parentElement as HTMLElement;

// cardOf is the result card whose header shows entry (the headword sits in the
// header row, a child of the card).
// cardOf finds a result card by its headword row (the entry is also bolded
// inside the card's examples, so a plain text lookup is ambiguous).
const cardOf = (entry: string) =>
  screen
    .getAllByTestId("result-word")
    .find((row) => row.textContent?.startsWith(entry))!
    .closest('[data-testid="quiz-result-card"]') as HTMLElement;

type Resolved<T> = T extends (...args: never[]) => Promise<infer R> ? R : never;
const asStd = (responses: unknown[]) =>
  ({ responses }) as unknown as Resolved<typeof quizClient.batchSubmitAnswers>;
const asRev = (responses: unknown[]) =>
  ({ responses }) as unknown as Resolved<typeof quizClient.batchSubmitReverseAnswers>;

function seedCombined(standard: Flashcard[], reverse: ReverseFlashcard[]) {
  const store = useQuizStore.getState();
  store.reset();
  store.setFeedbackInterval(10);
  store.setQuizType("combined");
  store.setFlashcards(standard);
  store.setReverseFlashcards(reverse);
}

function renderPage() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <VocabularyQuizPage />
    </ChakraProvider>,
  );
}

async function answer(user: ReturnType<typeof userEvent.setup>, text: string) {
  await user.type(screen.getByRole("textbox"), text);
  await user.click(screen.getByRole("button", { name: "Submit" }));
}

describe("VocabularyQuizPage combined session", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    useRootFamilyStore.getState().reset();
  });

  it("asks every Reverse card first, then Standard, and posts each answer to its own RPC", async () => {
    seedCombined(
      [standardCard(SHARED_ID, "break the ice"), standardCard(BigInt(1002), "hit the road")],
      [reverseCard(SHARED_ID, "to become angry", "He ______ when he heard the news.")],
    );
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([
      standardResponse("to start a conversation"),
      standardResponse("to leave"),
    ]));
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry"),
    ]));
    const user = userEvent.setup();
    renderPage();

    // Reverse first: the meaning is the prompt and the word stays masked.
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Meaning → Word · type the word");
    expect(screen.getByRole("heading", { name: "to become angry" })).toBeInTheDocument();
    expect(screen.getByText("He ______ when he heard the news.")).toBeInTheDocument();
    await answer(user, "lose one's temper");

    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Word → Meaning · type the meaning");
    expect(screen.getByRole("heading", { name: "break the ice" })).toBeInTheDocument();
    await answer(user, "to start a conversation");
    expect(screen.getByRole("heading", { name: "hit the road" })).toBeInTheDocument();
    await answer(user, "to leave");

    await screen.findByRole("heading", { name: "Feedback" });
    expect(quizClient.batchSubmitReverseAnswers).toHaveBeenCalledWith({
      answers: [expect.objectContaining({ noteId: SHARED_ID, answer: "lose one's temper", notebookName: "idioms" })],
    });
    expect(quizClient.batchSubmitAnswers).toHaveBeenCalledWith({
      answers: [
        expect.objectContaining({ noteId: SHARED_ID, answer: "to start a conversation" }),
        expect.objectContaining({ noteId: BigInt(1002), answer: "to leave" }),
      ],
    });

    // Each result is labeled with its direction.
    const labels = screen.getAllByTestId("result-quiz-type").map((el) => el.textContent);
    expect(labels.sort()).toEqual(["Meaning → Word", "Word → Meaning", "Word → Meaning"]);
    const state = useQuizStore.getState();
    expect(state.reverseResults.map((r) => r.expression)).toEqual(["lose one's temper"]);
    expect(state.results.map((r) => r.entry)).toEqual(["break the ice", "hit the road"]);
  });

  it("overrides and undoes each item by its own quiz type and attempt, even when both share a note id", async () => {
    seedCombined(
      [standardCard(SHARED_ID, "break the ice")],
      [reverseCard(SHARED_ID, "to become angry", "He ______ again.")],
    );
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([
      standardResponse("to start a conversation", { attemptId: BigInt(71) }),
    ]));
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry", { attemptId: BigInt(72) }),
    ]));
    quizClient.overrideAnswer.mockResolvedValue(overrideReply());
    quizClient.undoOverrideAnswer.mockResolvedValue(
      { correct: true, nextReviewDate: "2026-12-05" } as unknown as Resolved<typeof quizClient.undoOverrideAnswer>,
    );
    const user = userEvent.setup();
    renderPage();
    await answer(user, "lose one's temper");
    await answer(user, "to start a conversation");
    await screen.findByRole("heading", { name: "Feedback" });

    await user.click(await within(cardOf("lose one's temper")).findByRole("button", { name: "Mark as incorrect" }));
    await waitFor(() => expect(useQuizStore.getState().reverseResults[0].correct).toBe(false));
    expect(quizClient.overrideAnswer).toHaveBeenLastCalledWith(expect.objectContaining({
      noteId: SHARED_ID, quizType: client.QuizType.REVERSE, attemptId: BigInt(72), markCorrect: false,
    }));
    expect(useQuizStore.getState().results[0].correct).toBe(true);

    await user.click(await within(cardOf("break the ice")).findByRole("button", { name: "Mark as incorrect" }));
    await waitFor(() => expect(useQuizStore.getState().results[0].correct).toBe(false));
    expect(quizClient.overrideAnswer).toHaveBeenLastCalledWith(expect.objectContaining({
      noteId: SHARED_ID, quizType: client.QuizType.STANDARD, attemptId: BigInt(71), markCorrect: false,
    }));

    await user.click(await within(cardOf("lose one's temper")).findByRole("button", { name: "Undo override" }));
    await waitFor(() => expect(useQuizStore.getState().reverseResults[0].isOverridden).toBe(false));
    expect(quizClient.undoOverrideAnswer).toHaveBeenLastCalledWith(expect.objectContaining({
      noteId: SHARED_ID, quizType: client.QuizType.REVERSE, attemptId: BigInt(72),
    }));

    await user.click(await within(cardOf("break the ice")).findByRole("button", { name: "Undo override" }));
    await waitFor(() => expect(useQuizStore.getState().results[0].isOverridden).toBe(false));
    expect(quizClient.undoOverrideAnswer).toHaveBeenLastCalledWith(expect.objectContaining({
      noteId: SHARED_ID, quizType: client.QuizType.STANDARD, attemptId: BigInt(71),
    }));
    expect(quizClient.overrideAnswer).toHaveBeenCalledTimes(2);
    expect(quizClient.undoOverrideAnswer).toHaveBeenCalledTimes(2);
  }, 20000);

  it("shows a failed override's coded error on that card and leaves it unchanged", async () => {
    seedCombined(
      [standardCard(SHARED_ID, "break the ice")],
      [reverseCard(SHARED_ID, "to become angry", "He ______ again.")],
    );
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([
      standardResponse("to start a conversation", { attemptId: BigInt(71) }),
    ]));
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry", { correct: false, attemptId: BigInt(72) }),
    ]));
    const failure = "Couldn't find this answer in your history, so it wasn't marked correct. (Error OVR-102)";
    quizClient.overrideAnswer.mockRejectedValue(new ConnectError(failure, Code.NotFound));
    const user = userEvent.setup();
    renderPage();
    await answer(user, "lose one's temper");
    await answer(user, "to start a conversation");
    await screen.findByRole("heading", { name: "Feedback" });

    const reverseCardEl = cardOf("lose one's temper");
    await user.click(within(reverseCardEl).getByRole("button", { name: "Mark as correct" }));
    expect(await within(reverseCardEl).findByRole("alert")).toHaveTextContent(failure);
    expect(quizClient.overrideAnswer).toHaveBeenCalledWith(expect.objectContaining({
      quizType: client.QuizType.REVERSE, attemptId: BigInt(72),
    }));
    // The card and the store stay as they were; the other card is untouched.
    expect(within(reverseCardEl).getByRole("button", { name: "Mark as correct" })).toBeEnabled();
    expect(useQuizStore.getState().reverseResults[0].correct).toBe(false);
    expect(useQuizStore.getState().reverseResults[0].isOverridden).toBeFalsy();
    expect(within(cardOf("break the ice")).queryByRole("alert")).toBeNull();
  });

  it("runs the synonym retry for a Reverse answer inside a combined session", async () => {
    seedCombined(
      [standardCard(BigInt(1002), "hit the road")],
      [reverseCard(BigInt(1001), "to become angry", "He ______ again.")],
    );
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([standardResponse("to leave")]));
    quizClient.batchSubmitReverseAnswers
      .mockResolvedValueOnce(asRev([
        reverseResponse("lose one's temper", "to become angry", { correct: false, classification: "synonym", learnedAt: "" }),
      ]))
      .mockResolvedValueOnce(asRev([
        reverseResponse("lose one's temper", "to become angry", { reason: "exact word", attemptId: BigInt(12) }),
      ]));
    const user = userEvent.setup();
    renderPage();
    await answer(user, "get angry");
    await answer(user, "to leave");

    expect(await screen.findByText(/That's a valid synonym!/)).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "to become angry" })).toBeInTheDocument();
    await answer(user, "lose one's temper");

    await screen.findByRole("heading", { name: "Feedback" });
    expect(quizClient.batchSubmitReverseAnswers).toHaveBeenLastCalledWith({
      answers: [expect.objectContaining({ noteId: BigInt(1001), answer: "lose one's temper", acceptSynonymAsCorrect: true, synonymAnswer: "get angry" })],
    });
    expect(quizClient.batchSubmitAnswers).toHaveBeenCalledTimes(1);
    const reverse = useQuizStore.getState().reverseResults[0];
    expect(reverse.correct).toBe(true);
    expect(reverse.answer).toBe("get angry -> lose one's temper");
    expect(reverse.attemptId).toBe(BigInt(12));
    expect(useQuizStore.getState().results[0].entry).toBe("hit the road");
  });

  it("overrides a synonym accepted on retry by the retry's attempt, as a Reverse answer", async () => {
    seedCombined(
      [standardCard(BigInt(1001), "hit the road")],
      [reverseCard(BigInt(1001), "to become angry", "He ______ again.")],
    );
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([standardResponse("to leave", { attemptId: BigInt(31) })]));
    quizClient.batchSubmitReverseAnswers
      // A synonym awaiting the retry saves nothing: no attempt yet.
      .mockResolvedValueOnce(asRev([
        reverseResponse("lose one's temper", "to become angry", { correct: false, classification: "synonym", learnedAt: "" }),
      ]))
      .mockResolvedValueOnce(asRev([
        reverseResponse("lose one's temper", "to become angry", { classification: "synonym", reason: "a synonym", attemptId: BigInt(32) }),
      ]));
    quizClient.overrideAnswer.mockResolvedValue(overrideReply());
    const user = userEvent.setup();
    renderPage();
    await answer(user, "get angry");
    await answer(user, "to leave");
    await screen.findByText(/That's a valid synonym!/);
    await answer(user, "be cross");

    await screen.findByRole("heading", { name: "Feedback" });
    await user.click(within(cardOf("lose one's temper")).getByRole("button", { name: "Mark as incorrect" }));
    await waitFor(() => expect(quizClient.overrideAnswer).toHaveBeenCalledTimes(1));
    expect(quizClient.overrideAnswer).toHaveBeenCalledWith(expect.objectContaining({
      noteId: BigInt(1001), quizType: client.QuizType.REVERSE, attemptId: BigInt(32), markCorrect: false,
    }));
  });

  it("shows a synonym retry the server could not save as not saved", async () => {
    seedCombined(
      [standardCard(BigInt(1002), "hit the road")],
      [reverseCard(BigInt(1001), "to become angry", "He ______ again.")],
    );
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([standardResponse("to leave", { attemptId: BigInt(31) })]));
    quizClient.batchSubmitReverseAnswers
      .mockResolvedValueOnce(asRev([
        reverseResponse("lose one's temper", "to become angry", { correct: false, classification: "synonym", learnedAt: "" }),
      ]))
      .mockResolvedValueOnce(asRev([notSaved(notSavedMessage)]));
    const user = userEvent.setup();
    renderPage();
    await answer(user, "get angry");
    await answer(user, "to leave");
    await screen.findByText(/That's a valid synonym!/);
    await user.click(screen.getByRole("button", { name: "Don't Know" }));

    const section = await sectionOf("Not saved");
    expect(within(section).getByText("to become angry")).toBeInTheDocument();
    expect(within(section).getByRole("alert")).toHaveTextContent(notSavedMessage);
    expect(screen.getByText("Not saved: 1")).toBeInTheDocument();
    expect(screen.getByText("Answered: 2")).toBeInTheDocument();
  });

  it("shows which direction failed to grade and retries only that one", async () => {
    seedCombined(
      [standardCard(BigInt(1002), "hit the road")],
      [reverseCard(BigInt(1001), "to become angry", "He ______ again.")],
    );
    quizClient.batchSubmitAnswers
      .mockRejectedValueOnce(new ConnectError("grader unavailable", Code.Unavailable))
      .mockResolvedValueOnce(asStd([standardResponse("to leave")]));
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry"),
    ]));
    const user = userEvent.setup();
    renderPage();
    await answer(user, "lose one's temper");
    await answer(user, "to leave");

    expect(await screen.findByRole("alert")).toHaveTextContent("Word → Meaning: grader unavailable");
    // Nothing is shown as graded until the whole batch is.
    expect(useQuizStore.getState().reverseResults).toEqual([]);

    await user.click(screen.getByRole("button", { name: "Retry grading" }));
    await screen.findByRole("heading", { name: "Feedback" });
    expect(quizClient.batchSubmitAnswers).toHaveBeenCalledTimes(2);
    // The Reverse answer was saved by the first call; it is not saved twice.
    expect(quizClient.batchSubmitReverseAnswers).toHaveBeenCalledTimes(1);
    expect(useQuizStore.getState().reverseResults).toHaveLength(1);
    expect(useQuizStore.getState().results).toHaveLength(1);
  });

  it("keeps an answer the server could not save, in either direction, under Not saved with its reason", async () => {
    seedCombined(
      [standardCard(SHARED_ID, "break the ice"), standardCard(BigInt(1002), "hit the road")],
      [reverseCard(SHARED_ID, "to become angry", "He ______ again."), reverseCard(BigInt(1003), "to leave", "We ______ at dawn.")],
    );
    const standardMessage = "This answer wasn't saved. (Error SAV-208)";
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([
      standardResponse("to start a conversation", { correct: false, attemptId: BigInt(71) }),
      notSaved(standardMessage),
    ]));
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry", { attemptId: BigInt(72) }),
      notSaved(notSavedMessage),
    ]));
    const user = userEvent.setup();
    const { unmount } = renderPage();
    for (let i = 0; i < 4; i++) {
      await user.click(screen.getByRole("button", { name: "Don't Know" }));
    }

    const section = await sectionOf("Not saved");
    // Every answer is kept: 4 answered, 2 of them not saved, none dropped.
    expect(screen.getByText("Answered: 4")).toBeInTheDocument();
    expect(screen.getByText("Correct: 1")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();
    expect(screen.getByText("Not saved: 2")).toBeInTheDocument();
    expect(useQuizStore.getState().results).toHaveLength(2);
    expect(useQuizStore.getState().reverseResults).toHaveLength(2);

    // Each unsaved card says what it asked, which direction, and why it wasn't
    // saved — and offers nothing to override or exclude.
    expect(within(section).getAllByTestId("result-word").some((row) => row.textContent?.startsWith("hit the road"))).toBe(true);
    expect(within(section).getByText("to leave")).toBeInTheDocument();
    expect(within(section).getAllByTestId("result-quiz-type").map((el) => el.textContent).sort())
      .toEqual(["Meaning → Word", "Word → Meaning"]);
    expect(within(section).getAllByRole("alert").map((el) => el.textContent).sort())
      .toEqual([standardMessage, notSavedMessage].sort());
    expect(within(section).queryByRole("button", { name: /Mark as|Exclude/ })).toBeNull();

    // The saved answers keep their actions.
    const incorrect = await sectionOf("Incorrect");
    expect(within(incorrect).getByTestId("result-word")).toHaveTextContent("break the ice");
    expect(within(incorrect).getByRole("button", { name: "Mark as correct" })).toBeInTheDocument();

    // The session summary counts them the same way.
    unmount();
    render(<ChakraProvider value={defaultSystem}><SessionCompletePage /></ChakraProvider>);
    await waitFor(() => expect(screen.getByText("Answered: 4 words")).toBeInTheDocument());
    expect(screen.getByText("Not saved: 2")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();
  });

  it("offers the pronounce button on a Standard prompt but never on a Reverse prompt", async () => {
    vi.stubGlobal("speechSynthesis", {
      speak: vi.fn(),
      cancel: vi.fn(),
      getVoices: () => [],
      addEventListener: vi.fn(),
      removeEventListener: vi.fn(),
    });
    try {
      seedCombined(
        [standardCard(BigInt(1002), "hit the road")],
        [reverseCard(BigInt(1001), "to become angry", "He ______ again.")],
      );
      const user = userEvent.setup();
      renderPage();
      // Reverse prompt: the word is the hidden answer.
      expect(screen.queryByLabelText(/Play pronunciation/)).not.toBeInTheDocument();
      await answer(user, "lose one's temper");
      expect(await screen.findByLabelText("Play pronunciation of hit the road")).toBeInTheDocument();
    } finally {
      vi.unstubAllGlobals();
    }
  });
});

describe("VocabularyQuizPage single direction", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    useRootFamilyStore.getState().reset();
  });

  it("a Standard-only session asks only Standard cards and labels nothing", async () => {
    const store = useQuizStore.getState();
    store.reset();
    store.setQuizType("standard");
    store.setFlashcards([standardCard(BigInt(1002), "hit the road")]);
    store.setReverseFlashcards([reverseCard(BigInt(1001), "to become angry", "He ______ again.")]);
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([standardResponse("to leave")]));
    const user = userEvent.setup();
    renderPage();

    expect(screen.queryByTestId("quiz-direction")).not.toBeInTheDocument();
    expect(screen.getByText("1 / 1")).toBeInTheDocument();
    await answer(user, "to leave");
    await screen.findByRole("heading", { name: "Feedback" });
    expect(quizClient.batchSubmitReverseAnswers).not.toHaveBeenCalled();
    expect(screen.queryByTestId("result-quiz-type")).not.toBeInTheDocument();
  });

  it("a Standard-only session shows an unsaved answer under Not saved and marks the saved one by its attempt", async () => {
    const store = useQuizStore.getState();
    store.reset();
    store.setQuizType("standard");
    store.setFlashcards([standardCard(BigInt(1), "lose one's temper"), standardCard(BigInt(2), "hit the road")]);
    const message = "This answer wasn't saved. (Error SAV-208)";
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([
      standardResponse("to become angry", { correct: false, attemptId: BigInt(41) }),
      notSaved(message),
    ]));
    quizClient.overrideAnswer.mockResolvedValue(overrideReply({ originalQuality: 1, originalStatus: "misunderstood" }));
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("button", { name: "Don't Know" }));
    await user.click(screen.getByRole("button", { name: "Don't Know" }));

    const section = await sectionOf("Not saved");
    expect(within(section).getAllByTestId("result-word")[0]).toHaveTextContent("hit the road");
    expect(within(section).getByRole("alert").textContent).toBe(message);
    expect(screen.getByText("Answered: 2")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();

    const incorrect = await sectionOf("Incorrect");
    await user.click(within(incorrect).getByRole("button", { name: "Mark as correct" }));
    await waitFor(() => expect(quizClient.overrideAnswer).toHaveBeenCalledTimes(1));
    expect(quizClient.overrideAnswer).toHaveBeenCalledWith(expect.objectContaining({
      noteId: BigInt(1), quizType: client.QuizType.STANDARD, attemptId: BigInt(41), markCorrect: true,
    }));
  });

  it("a Reverse-only session shows an unsaved answer with the meaning it asked about", async () => {
    const store = useQuizStore.getState();
    store.reset();
    store.setQuizType("reverse");
    store.setReverseFlashcards([
      reverseCard(BigInt(1), "to become angry", "He ______ again."),
      reverseCard(BigInt(2), "to start a conversation", "She tried to ______."),
    ]);
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry", { correct: false, attemptId: BigInt(11) }),
      notSaved(notSavedMessage),
    ]));
    const user = userEvent.setup();
    renderPage();
    await user.click(screen.getByRole("button", { name: "Don't Know" }));
    await user.click(screen.getByRole("button", { name: "Don't Know" }));

    const section = await sectionOf("Not saved");
    expect(within(section).getByText("to start a conversation")).toBeInTheDocument();
    expect(within(section).getByRole("alert")).toHaveTextContent(notSavedMessage);
    expect(within(section).queryByRole("button", { name: /Mark as|Exclude/ })).toBeNull();
    expect(screen.getByText("Answered: 2")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();
    expect(quizClient.batchSubmitAnswers).not.toHaveBeenCalled();
  });
});

// A Roots round of one invented root family: two words to sort into Group 1.
const glorb = { notebookId: "idioms", origin: "glorbare", language: "Latin", sense: "" };
const rootRound = {
  families: [glorb], targets: [glorb], words: ["glorbify", "glorpish"], hasNotRelatedGroup: false,
} as unknown as client.RootFamilyRound;

function rootResponse(meaningCorrect: boolean) {
  return {
    families: [{
      key: glorb, origin: "glorbare", language: "Latin", meaning: "to shine", note: "",
      englishForms: ["glorb"], forms: [], sortedCorrectly: true, meaningCorrect, correct: meaningCorrect,
      meaningAnswer: "to glow", meaningReason: "", matchedGroup: 1, learnedAt: "2026-12-01",
      nextReviewDate: "", attemptId: BigInt(91), counted: true,
      members: [
        { word: "glorbify", meaning: "to make something shine", inRound: true, placedCorrectly: true, placedGroup: 1 },
        { word: "glorpish", meaning: "slightly shiny", inRound: true, placedCorrectly: true, placedGroup: 1 },
      ],
    }],
    lookAlikes: [],
  } as unknown as Resolved<typeof quizClient.submitRootFamilyRound>;
}

// answerRootRound sorts both words into Group 1 and names the root.
async function answerRootRound(user: ReturnType<typeof userEvent.setup>, meaning: string) {
  for (const word of ["glorbify", "glorpish"]) {
    await user.click(screen.getByRole("button", { name: word }));
    await user.click(screen.getByRole("group", { name: "Group 1" }));
  }
  await user.click(screen.getByRole("button", { name: "Next: name the groups" }));
  await user.type(screen.getByLabelText("What does the shared root of Group 1 mean?"), meaning);
  await user.click(screen.getByRole("button", { name: "Check answers" }));
}

describe("VocabularyQuizPage with Roots", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    useRootFamilyStore.getState().reset();
  });

  it("asks Reverse, then Standard, then the Roots rounds last, each to its own RPC", async () => {
    seedCombined(
      [standardCard(BigInt(1002), "hit the road")],
      [reverseCard(BigInt(1001), "to become angry", "He ______ again.")],
    );
    useRootFamilyStore.getState().setRounds([rootRound]);
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([standardResponse("to leave", { attemptId: BigInt(31) })]));
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry", { attemptId: BigInt(32) }),
    ]));
    quizClient.submitRootFamilyRound.mockResolvedValue(rootResponse(true));
    const user = userEvent.setup();
    renderPage();

    // Reverse first, then Standard; the Roots round only after both.
    expect(screen.getByText("1 / 3")).toBeInTheDocument();
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Meaning → Word · type the word");
    expect(screen.queryByRole("button", { name: "glorbify" })).not.toBeInTheDocument();
    await answer(user, "lose one's temper");
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Word → Meaning · type the meaning");
    expect(screen.queryByRole("button", { name: "glorbify" })).not.toBeInTheDocument();
    await answer(user, "to leave");

    // The words' feedback, labeled by kind, then on to Roots (not the summary).
    await screen.findByRole("heading", { name: "Feedback" });
    expect(screen.getAllByTestId("result-quiz-type").map((el) => el.textContent).sort()).toEqual(["Meaning → Word", "Word → Meaning"]);
    expect(screen.queryByRole("button", { name: "See summary" })).not.toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(screen.getByText("3 / 3")).toBeInTheDocument();
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Roots · round 1 of 1");
    await answerRootRound(user, "to shine");
    await screen.findByTestId("root-family-feedback");
    expect(quizClient.submitRootFamilyRound).toHaveBeenCalledWith({
      families: [glorb],
      targets: [glorb],
      groups: [{ words: ["glorbify", "glorpish"], meaning: "to shine" }],
      notRelated: [],
    });
    expect(quizClient.submitRelearnRootFamilyRound).not.toHaveBeenCalled();

    await user.click(screen.getByRole("button", { name: "Finish" }));
    expect(pushMock).toHaveBeenCalledWith("/quiz/complete");
    expect(useRootFamilyStore.getState().results).toHaveLength(1);
    expect(quizClient.batchSubmitReverseAnswers).toHaveBeenCalledTimes(1);
    expect(quizClient.batchSubmitAnswers).toHaveBeenCalledTimes(1);
  });

  it("asks a Roots round right after a feedback screen, never inside a feedback batch", async () => {
    seedCombined(
      [standardCard(BigInt(1002), "hit the road"), standardCard(BigInt(1003), "break the ice")],
      [reverseCard(BigInt(1001), "to become angry", "He ______ again.")],
    );
    useQuizStore.getState().setFeedbackInterval(2);
    // The mixer put the round after the first card; it waits for the
    // feedback screen after the second.
    useQuizStore.getState().setSessionPlan([
      { kind: "standard", index: 0 },
      { kind: "roots", index: 0 },
      { kind: "standard", index: 1 },
      { kind: "reverse", index: 0 },
    ]);
    useRootFamilyStore.getState().setRounds([rootRound]);
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([
      standardResponse("to leave", { attemptId: BigInt(31) }),
      standardResponse("to start a conversation", { attemptId: BigInt(33) }),
    ]));
    quizClient.batchSubmitReverseAnswers.mockResolvedValue(asRev([
      reverseResponse("lose one's temper", "to become angry", { attemptId: BigInt(32) }),
    ]));
    quizClient.submitRootFamilyRound.mockResolvedValue(rootResponse(true));
    const user = userEvent.setup();
    renderPage();

    // Both Word → Meaning cards of the batch first: no feedback in between.
    expect(screen.getByText("1 / 4")).toBeInTheDocument();
    await answer(user, "to leave");
    expect(screen.getByText("2 / 4")).toBeInTheDocument();
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Word → Meaning · type the meaning");
    expect(quizClient.batchSubmitAnswers).not.toHaveBeenCalled();
    await answer(user, "to start a conversation");
    await screen.findByRole("heading", { name: "Feedback" });
    expect(quizClient.batchSubmitAnswers).toHaveBeenCalledWith({
      answers: [
        expect.objectContaining({ noteId: BigInt(1002) }),
        expect.objectContaining({ noteId: BigInt(1003) }),
      ],
    });
    await user.click(screen.getByRole("button", { name: "Continue" }));

    // The Roots round right after that feedback screen, then the next batch.
    expect(screen.getByText("3 / 4")).toBeInTheDocument();
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Roots · round 1 of 1");
    await answerRootRound(user, "to shine");
    await screen.findByTestId("root-family-feedback");
    await user.click(screen.getByRole("button", { name: "Continue" }));

    expect(screen.getByText("4 / 4")).toBeInTheDocument();
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Meaning → Word · type the word");
    await answer(user, "lose one's temper");
    await screen.findByRole("heading", { name: "Feedback" });
    expect(quizClient.batchSubmitReverseAnswers).toHaveBeenCalledWith({
      answers: [expect.objectContaining({ noteId: BigInt(1001), answer: "lose one's temper" })],
    });
    await user.click(screen.getByRole("button", { name: "See summary" }));
    expect(pushMock).toHaveBeenCalledWith("/quiz/complete");
    expect(useQuizStore.getState().results).toHaveLength(2);
    expect(useQuizStore.getState().reverseResults).toHaveLength(1);
    expect(useRootFamilyStore.getState().results).toHaveLength(1);
  });

  it("asks a round the plan puts first after the first feedback screen", async () => {
    seedCombined([standardCard(BigInt(1002), "hit the road")], []);
    useQuizStore.getState().setSessionPlan([
      { kind: "roots", index: 0 },
      { kind: "standard", index: 0 },
    ]);
    useRootFamilyStore.getState().setRounds([rootRound]);
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([standardResponse("to leave", { attemptId: BigInt(31) })]));
    quizClient.submitRootFamilyRound.mockResolvedValue(rootResponse(true));
    const user = userEvent.setup();
    renderPage();

    expect(screen.getByText("1 / 2")).toBeInTheDocument();
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Word → Meaning · type the meaning");
    await answer(user, "to leave");
    await screen.findByRole("heading", { name: "Feedback" });
    await user.click(screen.getByRole("button", { name: "Continue" }));
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Roots · round 1 of 1");
    await answerRootRound(user, "to shine");
    await screen.findByTestId("root-family-feedback");
    await user.click(screen.getByRole("button", { name: "Finish" }));
    expect(pushMock).toHaveBeenCalledWith("/quiz/complete");
  });

  it("marks a word and a Roots meaning in the session; the summary shows Undo for both, and Undo works there", async () => {
    seedCombined([standardCard(BigInt(1002), "hit the road")], []);
    useQuizStore.getState().setQuizType("standard");
    useRootFamilyStore.getState().setRounds([rootRound]);
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([
      standardResponse("to leave", { correct: false, attemptId: BigInt(31) }),
    ]));
    quizClient.submitRootFamilyRound.mockResolvedValue(rootResponse(false));
    const savedOriginal = { status: "misunderstood", quality: 1, intervalDays: 0 };
    quizClient.overrideRootFamilyMeaning.mockResolvedValue({
      meaningCorrect: true, correct: true, nextReviewDate: "2026-12-08", original: savedOriginal,
    } as unknown as Resolved<typeof quizClient.overrideRootFamilyMeaning>);
    quizClient.overrideAnswer.mockResolvedValue(overrideReply({ originalQuality: 1, originalStatus: "misunderstood", originalIntervalDays: 0 }));
    const user = userEvent.setup();
    const { unmount } = renderPage();
    await answer(user, "to go");
    await screen.findByRole("heading", { name: "Feedback" });
    // The word, marked correct during the session.
    await user.click(await within(cardOf("hit the road")).findByRole("button", { name: "Mark as correct" }));
    await within(cardOf("hit the road")).findByRole("button", { name: "Undo override" });
    await user.click(screen.getByRole("button", { name: "Continue" }));
    await answerRootRound(user, "to glow");

    const card = await screen.findByTestId("root-family-feedback");
    await user.click(within(card).getByRole("button", { name: "Mark as correct" }));
    await waitFor(() => expect(within(card).getByRole("button", { name: "Undo" })).toBeInTheDocument());
    expect(quizClient.overrideRootFamilyMeaning).toHaveBeenCalledWith({ attemptId: BigInt(91), markCorrect: true });
    await user.click(screen.getByRole("button", { name: "Finish" }));
    expect(useRootFamilyStore.getState().results[0].families[0].correct).toBe(true);

    // The summary: words and root families side by side, labeled, all
    // counted — and both marks still undoable, not offered again.
    unmount();
    render(<ChakraProvider value={defaultSystem}><SessionCompletePage /></ChakraProvider>);
    expect(await screen.findByText("Answered: 2 (1 word, 1 root family)")).toBeInTheDocument();
    expect(screen.getByText("Correct: 2")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 0")).toBeInTheDocument();
    expect(screen.getByTestId("result-quiz-type")).toHaveTextContent("Word → Meaning");
    const roots = screen.getByTestId("root-family-results");
    expect(within(roots).getByRole("heading", { name: "Roots" })).toBeInTheDocument();
    expect(within(roots).getByText("glorpish")).toBeInTheDocument();
    expect(within(roots).queryByRole("button", { name: /Mark as/ })).toBeNull();
    expect(within(cardOf("hit the road")).queryByRole("button", { name: /Mark as/ })).toBeNull();

    // Undo on the summary restores what the session's mark replaced.
    quizClient.undoRootFamilyOverride.mockResolvedValue({
      meaningCorrect: false, correct: false, nextReviewDate: "",
    } as unknown as Resolved<typeof quizClient.undoRootFamilyOverride>);
    await user.click(within(roots).getByRole("button", { name: "Undo" }));
    await waitFor(() => expect(useRootFamilyStore.getState().results[0].families[0].correct).toBe(false));
    expect(quizClient.undoRootFamilyOverride).toHaveBeenCalledWith({ attemptId: BigInt(91), original: savedOriginal });
    expect(await within(roots).findByRole("button", { name: "Mark as correct" })).toBeInTheDocument();

    quizClient.undoOverrideAnswer.mockResolvedValue(
      { correct: false, nextReviewDate: "" } as unknown as Resolved<typeof quizClient.undoOverrideAnswer>,
    );
    await user.click(within(cardOf("hit the road")).getByRole("button", { name: "Undo override" }));
    await waitFor(() => expect(useQuizStore.getState().results[0].correct).toBe(false));
    expect(quizClient.undoOverrideAnswer).toHaveBeenCalledWith(expect.objectContaining({
      noteId: BigInt(1002), attemptId: BigInt(31), originalQuality: 1, originalStatus: "misunderstood",
    }));
    expect(screen.getByText("Incorrect: 2")).toBeInTheDocument();
  });

  it("runs a Roots-only session straight into its rounds", async () => {
    seedCombined([], []);
    useQuizStore.getState().setQuizType("standard");
    useRootFamilyStore.getState().setRounds([rootRound, rootRound]);
    quizClient.submitRootFamilyRound.mockResolvedValue(rootResponse(true));
    const user = userEvent.setup();
    renderPage();

    expect(screen.getByText("1 / 2")).toBeInTheDocument();
    expect(screen.queryByTestId("quiz-direction")).not.toBeInTheDocument();
    expect(screen.queryByRole("textbox")).not.toBeInTheDocument();
    await answerRootRound(user, "to shine");
    await user.click(await screen.findByRole("button", { name: "Next round" }));
    expect(screen.getByText("2 / 2")).toBeInTheDocument();
    await answerRootRound(user, "to shine");
    await user.click(await screen.findByRole("button", { name: "Finish" }));
    expect(pushMock).toHaveBeenCalledWith("/quiz/complete");
    expect(pushMock).not.toHaveBeenCalledWith("/");
    expect(useRootFamilyStore.getState().results).toHaveLength(2);
  });
});

// A round of a due family (glorbare, the target) sorted against one that
// isn't due (vexanare, a companion).
const vexan = { notebookId: "idioms", origin: "vexanare", language: "Latin", sense: "" };
const companionRound = {
  families: [glorb, vexan], targets: [glorb], words: ["glorbify", "glorpish", "vexanate", "vexantry"], hasNotRelatedGroup: false,
} as unknown as client.RootFamilyRound;

function familyResult(key: typeof glorb, origin: string, counted: boolean, members: string[]) {
  return {
    key, origin, language: "Latin", meaning: "a meaning", note: "", englishForms: [], forms: [],
    sortedCorrectly: true, meaningCorrect: true, correct: true, meaningAnswer: "a meaning", meaningReason: "",
    matchedGroup: 1, learnedAt: counted ? "2026-12-01" : "", nextReviewDate: counted ? "2026-12-08" : "",
    attemptId: BigInt(counted ? 91 : 0), counted,
    members: members.map((word) => ({ word, meaning: `meaning of ${word}`, inRound: true, placedCorrectly: true, placedGroup: 1 })),
  };
}

describe("VocabularyQuizPage Roots companions", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    useRootFamilyStore.getState().reset();
  });

  it("sends the round's targets, labels the companion, and counts only the target", async () => {
    seedCombined([], []);
    useRootFamilyStore.getState().setRounds([companionRound]);
    quizClient.submitRootFamilyRound.mockResolvedValue({
      families: [
        familyResult(glorb, "glorbare", true, ["glorbify", "glorpish"]),
        familyResult(vexan, "vexanare", false, ["vexanate", "vexantry"]),
      ],
      lookAlikes: [],
    } as unknown as Resolved<typeof quizClient.submitRootFamilyRound>);
    const user = userEvent.setup();
    const { unmount } = renderPage();

    for (const [word, group] of [["glorbify", 1], ["glorpish", 1], ["vexanate", 2], ["vexantry", 2]] as const) {
      await user.click(screen.getByRole("button", { name: word }));
      await user.click(screen.getByRole("group", { name: `Group ${group}` }));
    }
    await user.click(screen.getByRole("button", { name: "Next: name the groups" }));
    await user.type(screen.getByLabelText("What does the shared root of Group 1 mean?"), "to shine");
    await user.type(screen.getByLabelText("What does the shared root of Group 2 mean?"), "to carry");
    await user.click(screen.getByRole("button", { name: "Check answers" }));

    await screen.findAllByTestId("root-family-feedback");
    expect(quizClient.submitRootFamilyRound).toHaveBeenCalledWith(
      expect.objectContaining({ families: [glorb, vexan], targets: [glorb] }),
    );
    // The companion: labeled, nothing to mark; the target: scheduled, markable.
    const cards = screen.getAllByTestId("root-family-feedback");
    const companionCard = cards.find((c) => within(c).queryByText(/vexanare/))!;
    const targetCard = cards.find((c) => within(c).queryByText(/glorbare/))!;
    expect(within(companionCard).getByTestId("root-family-companion")).toHaveTextContent("Companion — not counted.");
    expect(within(companionCard).queryByRole("button", { name: /Mark as/ })).toBeNull();
    expect(within(targetCard).queryByTestId("root-family-companion")).toBeNull();
    expect(within(targetCard).getByText("Next review: 2026-12-08")).toBeInTheDocument();
    expect(within(targetCard).getByRole("button", { name: "Mark as incorrect" })).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Finish" }));

    // The summary shows both families but counts only the target.
    unmount();
    render(<ChakraProvider value={defaultSystem}><SessionCompletePage /></ChakraProvider>);
    expect(await screen.findByText("Answered: 1 (0 words, 1 root family)")).toBeInTheDocument();
    expect(screen.getByText("Correct: 1")).toBeInTheDocument();
    expect(screen.getAllByTestId("root-family-feedback")).toHaveLength(2);
    expect(screen.getByTestId("root-family-companion")).toBeInTheDocument();
  });
});

function sentenceCard(noteId: bigint, entry: string, meaning: string, example?: { text: string; highlight?: string }): SentenceFlashcard {
  return {
    noteId,
    entry,
    originalEntry: "",
    meaning,
    notebookName: "idioms",
    examples: example ? [{ speaker: "", ...example }] : [],
  };
}

function sentenceResponse(entry: string, meaning: string, overrides: Record<string, unknown> = {}) {
  return {
    correct: true, entry, meaning, reason: "", correctedSentence: "", grammarNote: "", examples: [],
    learnedAt: "2026-12-01", nextReviewDate: "", senseId: "", error: "", attemptId: BigInt(0), ...overrides,
  };
}

const asSen = (responses: unknown[]) =>
  ({ responses }) as unknown as Resolved<typeof quizClient.batchSubmitSentenceAnswers>;

// before reports whether a comes before b in the document.
const before = (a: Element, b: Element) => !!(a.compareDocumentPosition(b) & Node.DOCUMENT_POSITION_FOLLOWING);

describe("VocabularyQuizPage Word → Sentence", () => {
  beforeEach(() => {
    vi.resetAllMocks();
    useRootFamilyStore.getState().reset();
    vi.stubGlobal("speechSynthesis", {
      speak: vi.fn(), cancel: vi.fn(), getVoices: () => [], addEventListener: vi.fn(), removeEventListener: vi.fn(),
    });
  });
  afterEach(() => {
    vi.unstubAllGlobals();
  });

  function seedSentences(cards: SentenceFlashcard[], standard: Flashcard[] = [], interval = 5) {
    const store = useQuizStore.getState();
    store.reset();
    store.setFeedbackInterval(interval);
    store.setQuizType(standard.length > 0 ? "standard" : "sentence");
    store.setFlashcards(standard);
    store.setSentenceFlashcards(cards);
  }

  it("prompts with only the word and its pronunciation, and keeps the meaning and model sentence for feedback", async () => {
    seedSentences([
      sentenceCard(BigInt(11), "break the ice", "to make people feel relaxed", { text: "He told a joke to break the ice." }),
    ]);
    renderPage();

    expect(screen.getByTestId("sentence-prompt-word")).toHaveTextContent("break the ice");
    expect(screen.queryByText("to make people feel relaxed")).not.toBeInTheDocument();
    expect(await screen.findByLabelText("Play pronunciation of break the ice")).toBeInTheDocument();
    expect(screen.getByText("Your sentence")).toBeInTheDocument();
    expect(screen.getByPlaceholderText("Write a sentence that uses the word")).toBeInTheDocument();
    // One quiz type: no label, and the model sentence is not a hint.
    expect(screen.queryByTestId("quiz-direction")).not.toBeInTheDocument();
    expect(screen.queryByText("He told a joke to break the ice.")).not.toBeInTheDocument();
  });

  it("grades the batch in one request and shows feedback in order: mark, word and meaning, your sentence, model sentence", async () => {
    seedSentences([
      sentenceCard(BigInt(11), "break the ice", "to make people feel relaxed", { text: "He told a joke to break the ice.", highlight: "break the ice" }),
      sentenceCard(BigInt(12), "lose one's temper", "to suddenly become angry"),
    ]);
    quizClient.batchSubmitSentenceAnswers.mockResolvedValue(asSen([
      sentenceResponse("break the ice", "to make people feel relaxed", {
        reason: "You use it for easing tension at a party.",
        correctedSentence: "She told a story to break the ice at the party.",
        grammarNote: "Start with a capital letter and end with a period.",
        examples: [{ text: "He told a joke to break the ice.", speaker: "", highlight: "break the ice" }],
        attemptId: BigInt(81),
      }),
      sentenceResponse("lose one's temper", "to suddenly become angry", { correct: false, reason: "skipped by user", attemptId: BigInt(82) }),
    ]));
    quizClient.overrideAnswer.mockResolvedValue(overrideReply());
    const user = userEvent.setup();
    renderPage();

    await answer(user, "she told a story to break the ice at the party");
    await user.click(screen.getByRole("button", { name: "Don't Know" }));
    await screen.findByRole("heading", { name: "Feedback" });

    expect(quizClient.batchSubmitSentenceAnswers).toHaveBeenCalledTimes(1);
    expect(quizClient.batchSubmitSentenceAnswers).toHaveBeenCalledWith({
      answers: [
        expect.objectContaining({ noteId: BigInt(11), sentence: "she told a story to break the ice at the party", isSkipped: false, notebookName: "idioms" }),
        expect.objectContaining({ noteId: BigInt(12), sentence: "", isSkipped: true }),
      ],
    });

    const card = screen.getAllByTestId("quiz-result-card").find((c) => c.textContent?.includes("break the ice"))!;
    const mark = within(card).getByTestId("result-status");
    const word = within(card).getByTestId("sentence-word");
    const yours = within(card).getByTestId("sentence-yours");
    const model = within(card).getByTestId("sentence-model");
    expect(mark).toHaveTextContent("Correct");
    expect(before(mark, word) && before(word, yours) && before(yours, model)).toBe(true);
    // The word is the one bold line of the word block; its meaning follows.
    expect(within(word).getByText("break the ice")).toHaveStyle({ fontWeight: "var(--chakra-font-weights-bold)" });
    expect(within(word).getByTestId("sentence-meaning")).toHaveTextContent("to make people feel relaxed");
    // The learner's sentence with its grammar correction (the grammar quiz's
    // diff rendering), the grammar note and the usage reason.
    expect(within(yours).getByText("You wrote")).toBeInTheDocument();
    expect(within(yours).getByText("Corrected")).toBeInTheDocument();
    expect(within(yours).getByText("Start with a capital letter and end with a period.")).toBeInTheDocument();
    expect(within(yours).getByTestId("sentence-reason")).toHaveTextContent("You use it for easing tension at a party.");
    // The model sentence bolds the word.
    expect(within(model).getByText("break the ice")).toHaveStyle({ fontWeight: "var(--chakra-font-weights-bold)" });

    // Don't know is a plain miss: no correction to show, not "Excluded".
    const missed = screen.getAllByTestId("quiz-result-card").find((c) => c.textContent?.includes("lose one's temper"))!;
    expect(within(missed).getByTestId("result-status")).toHaveTextContent("Incorrect");
    expect(within(missed).getByText("(skipped)")).toBeInTheDocument();
    expect(within(missed).queryByText("Corrected")).not.toBeInTheDocument();
    expect(within(missed).queryByTestId("sentence-model")).not.toBeInTheDocument();

    // Mark as correct rewrites exactly that attempt, as Word → Sentence.
    await user.click(within(missed).getByRole("button", { name: "Mark as correct" }));
    await waitFor(() => expect(useQuizStore.getState().sentenceResults[1].correct).toBe(true));
    expect(quizClient.overrideAnswer).toHaveBeenCalledWith(expect.objectContaining({
      noteId: BigInt(12), quizType: client.QuizType.SENTENCE, attemptId: BigInt(82), markCorrect: true,
    }));
  }, 20000);

  it("mixes Word → Sentence with Word → Meaning, each answer to its own RPC and labeled", async () => {
    seedSentences(
      [sentenceCard(BigInt(21), "call it a day", "to stop working")],
      [standardCard(BigInt(22), "hit the road")],
      10,
    );
    useQuizStore.getState().setSessionPlan([{ kind: "sentence", index: 0 }, { kind: "standard", index: 0 }]);
    quizClient.batchSubmitSentenceAnswers.mockResolvedValue(asSen([sentenceResponse("call it a day", "to stop working")]));
    quizClient.batchSubmitAnswers.mockResolvedValue(asStd([standardResponse("to leave")]));
    const user = userEvent.setup();
    renderPage();

    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Word → Sentence · write a sentence");
    await answer(user, "We were tired, so we called it a day.");
    expect(screen.getByTestId("quiz-direction")).toHaveTextContent("Word → Meaning · type the meaning");
    await answer(user, "to leave");
    await screen.findByRole("heading", { name: "Feedback" });

    expect(quizClient.batchSubmitSentenceAnswers).toHaveBeenCalledWith({
      answers: [expect.objectContaining({ noteId: BigInt(21), sentence: "We were tired, so we called it a day." })],
    });
    expect(quizClient.batchSubmitAnswers).toHaveBeenCalledWith({
      answers: [expect.objectContaining({ noteId: BigInt(22), answer: "to leave" })],
    });
    const labels = screen.getAllByTestId("result-quiz-type").map((el) => el.textContent);
    expect(labels.sort()).toEqual(["Word → Meaning", "Word → Sentence"]);
  });

  it("shows a grading failure with its error code and saves nothing until a retry succeeds", async () => {
    seedSentences([sentenceCard(BigInt(31), "break the ice", "to make people feel relaxed")]);
    const failure = "Couldn't check your sentences. Add an LLM API key in Settings to grade answers. (Error SNT-103)";
    quizClient.batchSubmitSentenceAnswers
      .mockRejectedValueOnce(new ConnectError(failure, Code.FailedPrecondition))
      .mockResolvedValueOnce(asSen([sentenceResponse("break the ice", "to make people feel relaxed")]));
    const user = userEvent.setup();
    renderPage();

    await answer(user, "He tried to break the ice with a smile.");
    expect(await screen.findByRole("alert")).toHaveTextContent(failure);
    expect(useQuizStore.getState().sentenceResults).toHaveLength(0);

    await user.click(screen.getByRole("button", { name: "Retry grading" }));
    await screen.findByRole("heading", { name: "Feedback" });
    expect(useQuizStore.getState().sentenceResults).toHaveLength(1);
  });
});
