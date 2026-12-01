import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import GrammarQuizPage from "./page";
import GrammarCompletePage from "./complete/page";
import { useGrammarStore } from "@/store/grammarStore";
import type { GrammarPostCard } from "@/lib/client";

const submitGrammarPost = vi.fn();
vi.mock("@/lib/client", () => ({
  quizClient: {
    submitGrammarPost: (...args: unknown[]) => submitGrammarPost(...args),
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
        assessment: "", category: "", nextReviewDate: "", learnedAt: "", error: notSavedMessage,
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
