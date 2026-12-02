import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, within, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import ReverseQuizPage from "./page";
import { useQuizStore, type ReverseFlashcard } from "@/store/quizStore";

const batchSubmitReverseAnswers = vi.fn();
const overrideAnswer = vi.fn();
vi.mock("@/lib/client", () => ({
  quizClient: {
    batchSubmitReverseAnswers: (...args: unknown[]) => batchSubmitReverseAnswers(...args),
    overrideAnswer: (...args: unknown[]) => overrideAnswer(...args),
  },
  QuizType: { STANDARD: 1, REVERSE: 2, FREEFORM: 3 },
  messageForRpcError: (_err: unknown, fallback: string) => fallback,
}));

vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn() }) }));

const card = (noteId: number, meaning: string): ReverseFlashcard => ({
  noteId: BigInt(noteId),
  meaning,
  contexts: [],
  notebookName: "idioms",
  storyTitle: "",
  sceneTitle: "",
});

const response = (over: Record<string, unknown>) => ({
  correct: false,
  expression: "",
  meaning: "",
  reason: "",
  contexts: [],
  classification: "",
  learnedAt: "",
  nextReviewDate: "",
  senseId: "",
  images: [],
  error: "",
  attemptId: BigInt(0),
  ...over,
});

const notSavedMessage = "This answer wasn't saved. This quiz session has expired — start the quiz again. (Error SAV-201)";

describe("reverse quiz: an answer the server could not save", () => {
  beforeEach(() => {
    batchSubmitReverseAnswers.mockReset();
    useQuizStore.getState().reset();
    useQuizStore.getState().setQuizType("reverse");
    useQuizStore.getState().setReverseFlashcards([card(1, "to become angry"), card(2, "to start a conversation")]);
  });

  const notSavedSection = async () =>
    (await screen.findByRole("heading", { name: "Not saved" })).parentElement as HTMLElement;

  it("is shown under Not saved with the meaning it asked about and the reason", async () => {
    batchSubmitReverseAnswers.mockResolvedValue({
      responses: [
        response({ expression: "lose one's temper", meaning: "to become angry", learnedAt: "2026-01-02" }),
        response({ error: notSavedMessage }),
      ],
    });
    render(<ChakraProvider value={defaultSystem}><ReverseQuizPage /></ChakraProvider>);
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));

    const section = await notSavedSection();
    expect(within(section).getByText("to start a conversation")).toBeInTheDocument();
    expect(within(section).getByRole("alert")).toHaveTextContent(notSavedMessage);
    expect(within(section).queryByRole("button", { name: /Mark as|Exclude/ })).toBeNull();
    expect(screen.getByText("Answered: 2")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 1")).toBeInTheDocument();
  });

  it("shows a synonym retry the server could not save as not saved", async () => {
    batchSubmitReverseAnswers
      .mockResolvedValueOnce({
        responses: [
          response({ expression: "lose one's temper", meaning: "to become angry", classification: "synonym" }),
          response({ expression: "break the ice", meaning: "to start a conversation", learnedAt: "2026-01-02" }),
        ],
      })
      .mockResolvedValueOnce({ responses: [response({ error: notSavedMessage })] });
    render(<ChakraProvider value={defaultSystem}><ReverseQuizPage /></ChakraProvider>);
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    // The synonym retry prompt: skip it too.
    fireEvent.click(await screen.findByRole("button", { name: "Don't Know" }));

    const section = await notSavedSection();
    expect(within(section).getByRole("alert")).toHaveTextContent(notSavedMessage);
    expect(screen.getByText("Not saved: 1")).toBeInTheDocument();
  });

  it("overrides a synonym accepted on retry by the retry's attempt", async () => {
    batchSubmitReverseAnswers
      .mockResolvedValueOnce({
        responses: [
          // A synonym awaiting the retry saves nothing: no attempt yet.
          response({ expression: "lose one's temper", meaning: "to become angry", classification: "synonym" }),
          response({ expression: "break the ice", meaning: "to start a conversation", learnedAt: "2026-01-02", attemptId: BigInt(11) }),
        ],
      })
      .mockResolvedValueOnce({
        responses: [response({
          expression: "lose one's temper", meaning: "to become angry", classification: "synonym",
          correct: true, reason: "a synonym", learnedAt: "2026-01-02", attemptId: BigInt(12),
        })],
      });
    overrideAnswer.mockResolvedValue({ nextReviewDate: "2026-01-03", originalQuality: 2, originalStatus: "understood", originalIntervalDays: 1 });
    render(<ChakraProvider value={defaultSystem}><ReverseQuizPage /></ChakraProvider>);
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    fireEvent.click(screen.getByRole("button", { name: "Don't Know" }));
    fireEvent.click(await screen.findByRole("button", { name: "Don't Know" }));

    const correctSection = (await screen.findByRole("heading", { name: "Correct" })).parentElement as HTMLElement;
    fireEvent.click(within(correctSection).getByRole("button", { name: "Mark as incorrect" }));

    await waitFor(() => expect(overrideAnswer).toHaveBeenCalledTimes(1));
    expect(overrideAnswer).toHaveBeenCalledWith(expect.objectContaining({ noteId: BigInt(1), attemptId: BigInt(12), markCorrect: false }));
  });
});
