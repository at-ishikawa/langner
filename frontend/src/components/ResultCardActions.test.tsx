import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { QuizResultCard } from "./QuizResultCard";
import { GrammarFeedbackCard } from "./GrammarFeedbackCard";
import { useQuizStore, type QuizResult } from "@/store/quizStore";
import { useGrammarStore, type GrammarResultState } from "@/store/grammarStore";
import { useQuizResultActions } from "@/lib/useQuizResultActions";
import { useGrammarResultActions } from "@/lib/useGrammarResultActions";
import { standardResultToItem } from "@/lib/quizResultItems";

const { quizClient } = vi.hoisted(() => ({
  quizClient: {
    overrideAnswer: vi.fn(),
    undoOverrideAnswer: vi.fn(),
    skipWord: vi.fn(),
    resumeWord: vi.fn(),
  },
}));

vi.mock("@/lib/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/client")>()),
  quizClient,
}));

const wrongAnswer: QuizResult = {
  noteId: BigInt(1),
  entry: "break the ice",
  answer: "to melt something",
  correct: false,
  meaning: "to initiate conversation",
  reason: "not the idiom's meaning",
  learnedAt: "2026-03-16",
  attemptId: BigInt(501),
};

const notFoundMessage = "Couldn't mark this answer correct. (Error OVR-102)";
const notFound = new ConnectError(notFoundMessage, Code.NotFound);

// StandardCard wires the card exactly like the quiz pages do: the store's
// result, the real useQuizResultActions handlers.
function StandardCard() {
  const results = useQuizStore((s) => s.results);
  const actions = useQuizResultActions("standard");
  return (
    <QuizResultCard
      item={standardResultToItem(results[0], 0)}
      onOverride={actions.handleOverride}
      onUndo={actions.handleUndo}
      onSkip={actions.handleSkip}
      onResume={actions.handleResume}
    />
  );
}

function renderStandard() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <StandardCard />
    </ChakraProvider>,
  );
}

function deferred<T>() {
  let resolve!: (v: T) => void;
  const promise = new Promise<T>((r) => {
    resolve = r;
  });
  return { promise, resolve };
}

describe("result card actions", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useQuizStore.getState().reset();
    useQuizStore.setState({ results: [wrongAnswer] });
  });

  it("flips the card to Correct only after the server confirms", async () => {
    quizClient.overrideAnswer.mockResolvedValue({
      nextReviewDate: "2026-03-23",
      originalQuality: 1,
      originalStatus: "misunderstood",
      originalIntervalDays: 1,
    });
    renderStandard();

    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));

    expect(await screen.findByRole("button", { name: "Undo override" })).toBeInTheDocument();
    expect(screen.getByText("Correct")).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
    expect(quizClient.overrideAnswer).toHaveBeenCalledWith(
      expect.objectContaining({ noteId: BigInt(1), attemptId: BigInt(501), markCorrect: true }),
    );
    expect(useQuizStore.getState().results[0].correct).toBe(true);
  });

  it("undoes the override of the same attempt", async () => {
    quizClient.overrideAnswer.mockResolvedValue({
      nextReviewDate: "2026-03-23",
      originalQuality: 1,
      originalStatus: "misunderstood",
      originalIntervalDays: 1,
    });
    quizClient.undoOverrideAnswer.mockResolvedValue({ correct: false, nextReviewDate: "2026-03-17" });
    renderStandard();
    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));
    fireEvent.click(await screen.findByRole("button", { name: "Undo override" }));

    expect(await screen.findByRole("button", { name: "Mark as correct" })).toBeInTheDocument();
    expect(quizClient.undoOverrideAnswer).toHaveBeenCalledWith(
      expect.objectContaining({ noteId: BigInt(1), attemptId: BigInt(501), originalQuality: 1, originalStatus: "misunderstood", originalIntervalDays: 1 }),
    );
  });

  it("offers no Mark as correct for an answer without a saved attempt", () => {
    useQuizStore.setState({ results: [{ ...wrongAnswer, attemptId: undefined }] });
    renderStandard();

    expect(screen.queryByRole("button", { name: "Mark as correct" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Exclude" })).toBeInTheDocument();
  });

  it("keeps the card Incorrect and shows the server's error on it when the override fails", async () => {
    quizClient.overrideAnswer.mockRejectedValue(notFound);
    renderStandard();

    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));

    // The server's message is shown exactly as sent: plain words and the code.
    expect((await screen.findByRole("alert")).textContent).toBe(notFoundMessage);
    expect(screen.getByText("Incorrect")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Mark as correct" })).toBeEnabled();
    expect(useQuizStore.getState().results[0].correct).toBe(false);
    expect(useQuizStore.getState().results[0].isOverridden).toBeFalsy();
  });

  it("disables the card's buttons while the request is in flight", async () => {
    const pending = deferred<{ nextReviewDate: string; originalQuality: number; originalStatus: string; originalIntervalDays: number }>();
    quizClient.overrideAnswer.mockReturnValue(pending.promise);
    renderStandard();

    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));

    await waitFor(() => expect(screen.getByRole("button", { name: "Mark as correct" })).toBeDisabled());
    expect(screen.getByRole("button", { name: "Exclude" })).toBeDisabled();
    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));
    expect(quizClient.overrideAnswer).toHaveBeenCalledTimes(1);

    pending.resolve({ nextReviewDate: "2026-03-23", originalQuality: 1, originalStatus: "misunderstood", originalIntervalDays: 1 });
    expect(await screen.findByRole("button", { name: "Undo override" })).toBeEnabled();
  });

  it("keeps the override and shows the error when Undo fails", async () => {
    quizClient.overrideAnswer.mockResolvedValue({
      nextReviewDate: "2026-03-23",
      originalQuality: 1,
      originalStatus: "misunderstood",
      originalIntervalDays: 1,
    });
    quizClient.undoOverrideAnswer.mockRejectedValue(
      new ConnectError("Couldn't undo this change. (Error OVR-108)", Code.NotFound),
    );
    renderStandard();
    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));
    fireEvent.click(await screen.findByRole("button", { name: "Undo override" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't undo this change. (Error OVR-108)");
    expect(screen.getByText("Correct")).toBeInTheDocument();
    expect(useQuizStore.getState().results[0].isOverridden).toBe(true);
  });

  it("does not mark the word Excluded when Exclude fails", async () => {
    quizClient.skipWord.mockRejectedValue(new ConnectError("connection reset", Code.Internal));
    renderStandard();

    fireEvent.click(screen.getByRole("button", { name: "Exclude" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't save this change. Please try again.");
    expect(screen.queryByText("Excluded")).not.toBeInTheDocument();
    expect(useQuizStore.getState().results[0].isSkipped).toBeFalsy();
  });

  it("shows an unexpected failure's error code too", async () => {
    quizClient.overrideAnswer.mockRejectedValue(
      new ConnectError("Couldn't mark this answer correct. (Error OVR-100)", Code.Internal),
    );
    renderStandard();

    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));

    expect((await screen.findByRole("alert")).textContent).toBe("Couldn't mark this answer correct. (Error OVR-100)");
  });
});

const grammarMiss: GrammarResultState = {
  postIndex: 0,
  noteId: BigInt(7),
  senseId: "correction-1",
  incorrect: "She go to school.",
  answer: "She goes to school.",
  correct: false,
  correctAnswer: "She goes to school.",
  reason: "third-person singular takes -s",
  assessment: "",
  category: "agreement",
  nextReviewDate: "",
  learnedAt: "2026-03-16",
  attemptId: BigInt(502),
};

function GrammarCard() {
  const results = useGrammarStore((s) => s.results);
  const actions = useGrammarResultActions();
  return (
    <GrammarFeedbackCard
      result={results[0]}
      index={0}
      onOverride={actions.handleOverride}
      onUndo={actions.handleUndo}
      onSkip={actions.handleSkip}
      onResume={actions.handleResume}
    />
  );
}

describe("grammar result card actions", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useGrammarStore.setState({ results: [grammarMiss] });
  });

  it("keeps the card Incorrect and shows the error on it when the override fails", async () => {
    quizClient.overrideAnswer.mockRejectedValue(notFound);
    render(
      <ChakraProvider value={defaultSystem}>
        <GrammarCard />
      </ChakraProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(notFoundMessage);
    expect(screen.getByText("Incorrect")).toBeInTheDocument();
    expect(useGrammarStore.getState().results[0].correct).toBe(false);
  });

  it("flips the card once the server confirms", async () => {
    quizClient.overrideAnswer.mockResolvedValue({
      nextReviewDate: "2026-03-23",
      originalQuality: 1,
      originalStatus: "misunderstood",
      originalIntervalDays: 1,
    });
    render(
      <ChakraProvider value={defaultSystem}>
        <GrammarCard />
      </ChakraProvider>,
    );

    fireEvent.click(screen.getByRole("button", { name: "Mark as correct" }));

    expect(await screen.findByRole("button", { name: "Undo override" })).toBeInTheDocument();
    expect(useGrammarStore.getState().results[0].correct).toBe(true);
    expect(quizClient.overrideAnswer).toHaveBeenCalledWith(
      expect.objectContaining({ noteId: BigInt(7), attemptId: BigInt(502), markCorrect: true }),
    );
  });
});
