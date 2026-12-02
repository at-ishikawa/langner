import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import QuizCardPage from "./page";
import SessionCompletePage from "../complete/page";
import { useQuizStore, type Flashcard } from "@/store/quizStore";

const batchSubmitAnswers = vi.fn();
const overrideAnswer = vi.fn();
vi.mock("@/lib/client", () => ({
  quizClient: {
    batchSubmitAnswers: (...args: unknown[]) => batchSubmitAnswers(...args),
    overrideAnswer: (...args: unknown[]) => overrideAnswer(...args),
  },
  QuizType: { STANDARD: 1, REVERSE: 2, FREEFORM: 3 },
  messageForRpcError: (_err: unknown, fallback: string) => fallback,
}));

const pushMock = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: pushMock }) }));

const card = (noteId: number, entry: string): Flashcard => ({
  noteId: BigInt(noteId),
  entry,
  originalEntry: entry,
  examples: [],
  notebookName: "idioms",
});

const response = (over: Record<string, unknown>) => ({
  correct: false,
  meaning: "",
  reason: "",
  learnedAt: "",
  nextReviewDate: "",
  senseId: "",
  images: [],
  error: "",
  attemptId: BigInt(0),
  ...over,
});

const notSavedMessage = "This answer wasn't saved. (Error SAV-208)";

function renderWithChakra(ui: React.ReactElement) {
  return render(<ChakraProvider value={defaultSystem}>{ui}</ChakraProvider>);
}

describe("standard quiz: an answer the server could not save", () => {
  beforeEach(() => {
    batchSubmitAnswers.mockReset();
    pushMock.mockReset();
    useQuizStore.getState().reset();
    useQuizStore.getState().setQuizType("standard");
    useQuizStore.getState().setFlashcards([card(1, "lose one's temper"), card(2, "hit the road")]);
    batchSubmitAnswers.mockResolvedValue({
      responses: [
        response({ meaning: "to become angry", learnedAt: "2026-01-02", senseId: "s1", attemptId: BigInt(41) }),
        response({ error: notSavedMessage }),
      ],
    });
  });

  it("is kept, shown as not saved with the reason, and never counted as incorrect", async () => {
    const { unmount } = renderWithChakra(<QuizCardPage />);
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));

    const heading = await screen.findByRole("heading", { name: "Not saved" });
    expect(screen.getByText("Answered: 2")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();
    expect(screen.getByText("Not saved: 1")).toBeInTheDocument();

    // The unsaved word sits under "Not saved" with the server's reason on its
    // own card, and has nothing to override or exclude.
    const notSavedSection = heading.parentElement as HTMLElement;
    expect(within(notSavedSection).getByText("hit the road")).toBeInTheDocument();
    // The server's message is shown as is — plain words and the error code.
    expect(within(notSavedSection).getByRole("alert").textContent).toBe(notSavedMessage);
    expect(within(notSavedSection).queryByRole("button", { name: /Mark as/ })).toBeNull();
    expect(within(notSavedSection).queryByRole("button", { name: "Exclude" })).toBeNull();

    // The saved wrong answer is the only Incorrect one and keeps its actions.
    const incorrectSection = screen.getByRole("heading", { name: "Incorrect" }).parentElement as HTMLElement;
    expect(within(incorrectSection).getByText("lose one's temper")).toBeInTheDocument();
    expect(within(incorrectSection).queryByText("hit the road")).toBeNull();
    expect(within(incorrectSection).getByRole("button", { name: "Mark as correct" })).toBeInTheDocument();

    // The session summary counts it the same way.
    unmount();
    renderWithChakra(<SessionCompletePage />);
    await waitFor(() => expect(screen.getByText("Answered: 2 words")).toBeInTheDocument());
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();
    expect(screen.getByText("Not saved: 1")).toBeInTheDocument();
    expect(screen.getByRole("alert")).toHaveTextContent(notSavedMessage);
  });

  it("marks the saved answer correct by the attempt the batch returned", async () => {
    overrideAnswer.mockResolvedValue({ nextReviewDate: "2026-01-09", originalQuality: 1, originalStatus: "misunderstood", originalIntervalDays: 1 });
    renderWithChakra(<QuizCardPage />);
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));

    const incorrectSection = (await screen.findByRole("heading", { name: "Incorrect" })).parentElement as HTMLElement;
    fireEvent.click(within(incorrectSection).getByRole("button", { name: "Mark as correct" }));

    await waitFor(() => expect(overrideAnswer).toHaveBeenCalledTimes(1));
    expect(overrideAnswer).toHaveBeenCalledWith(expect.objectContaining({ noteId: BigInt(1), attemptId: BigInt(41), markCorrect: true }));
  });
});
