import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import GrammarQuizPage from "./page";
import GrammarCompletePage from "./complete/page";
import { useGrammarStore } from "@/store/grammarStore";
import type { GrammarPostCard } from "@/lib/client";

const submitGrammarPost = vi.fn();
const overrideAnswer = vi.fn();
vi.mock("@/lib/client", () => ({
  quizClient: {
    submitGrammarPost: (...args: unknown[]) => submitGrammarPost(...args),
    overrideAnswer: (...args: unknown[]) => overrideAnswer(...args),
  },
  QuizType: { GRAMMAR: 8 },
  messageForRpcError: (_err: unknown, fallback: string) => fallback,
}));

vi.mock("next/navigation", () => ({ useRouter: () => ({ push: vi.fn(), replace: vi.fn() }) }));

const post = {
  notebookId: "journal",
  entryId: "day-1",
  title: "A walk",
  postText: "Yesterday I goed to the park.",
  blanks: [{ noteId: BigInt(7), senseId: "s-goed", incorrect: "goed", category: "verb", status: "" }],
} as unknown as GrammarPostCard;

const notSavedMessage = "This answer wasn't saved. This quiz session has expired — start the quiz again. (Error SAV-210)";

describe("grammar quiz: a blank the server could not save", () => {
  beforeEach(() => {
    Element.prototype.scrollIntoView = vi.fn();
    submitGrammarPost.mockReset();
    useGrammarStore.getState().seedPosts([post]);
    submitGrammarPost.mockResolvedValue({
      results: [{
        noteId: BigInt(7), senseId: "", correct: false, correctAnswer: "", incorrect: "", reason: "",
        assessment: "", category: "", nextReviewDate: "", learnedAt: "", attemptId: BigInt(0), error: notSavedMessage,
      }],
    });
  });

  it("marks the blank not saved in place and shows why on its card", async () => {
    const { unmount } = render(<ChakraProvider value={defaultSystem}><GrammarQuizPage /></ChakraProvider>);
    const input = screen.getByLabelText('Correction for "goed"');
    fireEvent.change(input, { target: { value: "went" } });
    fireEvent.keyDown(input, { key: "Enter" });

    const pill = await screen.findByRole("button", { name: "goed — not saved" });
    expect(screen.getByText(/1 correction was not saved/)).toBeInTheDocument();
    fireEvent.click(pill);
    await waitFor(() =>
      expect(screen.getByText(notSavedMessage)).toBeInTheDocument(),
    );
    expect(screen.queryByRole("button", { name: /Mark as|Exclude/ })).toBeNull();

    unmount();
    render(<ChakraProvider value={defaultSystem}><GrammarCompletePage /></ChakraProvider>);
    expect(screen.getByText("Answered: 1 corrections")).toBeInTheDocument();
    expect(screen.getByText("Incorrect: 0")).toBeInTheDocument();
    expect(screen.getByText("Not saved: 1")).toBeInTheDocument();
    expect(screen.getByRole("heading", { name: "Not saved" })).toBeInTheDocument();
  });
});

describe("grammar quiz: Mark as correct on a saved blank", () => {
  beforeEach(() => {
    Element.prototype.scrollIntoView = vi.fn();
    submitGrammarPost.mockReset();
    overrideAnswer.mockReset();
    useGrammarStore.getState().seedPosts([post]);
    submitGrammarPost.mockResolvedValue({
      results: [{
        noteId: BigInt(7), senseId: "s-goed", correct: false, correctAnswer: "went", incorrect: "goed", reason: "irregular past",
        assessment: "", category: "verb", nextReviewDate: "2026-01-03", learnedAt: "2026-01-02", attemptId: BigInt(99), error: "",
      }],
    });
    overrideAnswer.mockResolvedValue({ nextReviewDate: "2026-01-09", originalQuality: 1, originalStatus: "misunderstood", originalIntervalDays: 1 });
  });

  it("sends the attempt the post saved", async () => {
    render(<ChakraProvider value={defaultSystem}><GrammarQuizPage /></ChakraProvider>);
    const input = screen.getByLabelText('Correction for "goed"');
    fireEvent.change(input, { target: { value: "goned" } });
    fireEvent.keyDown(input, { key: "Enter" });

    fireEvent.click(await screen.findByRole("button", { name: "goed — incorrect" }));
    fireEvent.click(await screen.findByRole("button", { name: "Mark as correct" }));

    await waitFor(() => expect(overrideAnswer).toHaveBeenCalledTimes(1));
    expect(overrideAnswer).toHaveBeenCalledWith(expect.objectContaining({ noteId: BigInt(7), attemptId: BigInt(99), markCorrect: true }));
  });
});
