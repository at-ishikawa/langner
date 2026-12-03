import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import QuizHubPage from "./page";
import * as client from "@/lib/client";
import { useQuizStore } from "@/store/quizStore";

vi.mock("@/lib/client", () => ({
  quizClient: {
    getQuizOptions: vi.fn(),
    startQuiz: vi.fn(),
    startReverseQuiz: vi.fn(),
    startFreeformQuiz: vi.fn(),
  },
  messageForRpcError: (err: unknown, fallback: string) =>
    err instanceof Error && err.message ? err.message : fallback,
}));

const pushMock = vi.fn();
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: pushMock }),
}));

vi.mock("next/link", () => ({
  default: ({ children, ...props }: { children: React.ReactNode; href: string }) => (
    <a {...props}>{children}</a>
  ),
}));

type Resolved<T> = T extends (...args: never[]) => Promise<infer R> ? R : never;

function renderPage() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <QuizHubPage />
    </ChakraProvider>
  );
}

// "english-phrases": 2 words due in Standard, 1 in Reverse; the one due in
// Reverse is also due in Standard, so a session asking both asks 2 words
// (combinedReviewCount) — not 3. "idioms": 4 Standard, 3 Reverse, 5 combined.
const mockNotebooks = [
  {
    notebookId: "english-phrases",
    name: "English Phrases",
    reviewCount: 2,
    reverseReviewCount: 1,
    combinedReviewCount: 2,
    vocabularyCount: 2,
  },
  {
    notebookId: "idioms",
    name: "Idioms",
    reviewCount: 4,
    reverseReviewCount: 3,
    combinedReviewCount: 5,
    vocabularyCount: 6,
  },
];

const standardCards = [
  { noteId: 1n, entry: "break the ice", originalEntry: "", examples: [], notebookName: "english-phrases" },
];
const reverseCards = [
  { noteId: 2n, meaning: "to become angry", contexts: [], notebookName: "english-phrases", storyTitle: "", sceneTitle: "" },
];

async function openWords() {
  const user = userEvent.setup();
  renderPage();
  await waitFor(() => expect(screen.getByText("Notebook words")).toBeInTheDocument());
  await user.click(screen.getByText("Notebook words"));
  return user;
}

describe("QuizHubPage notebook-words start", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useQuizStore.getState().reset();
    pushMock.mockReset();
    vi.mocked(client.quizClient.getQuizOptions).mockResolvedValue({
      notebooks: mockNotebooks,
    } as unknown as Resolved<typeof client.quizClient.getQuizOptions>);
    vi.mocked(client.quizClient.startQuiz).mockResolvedValue({
      flashcards: standardCards,
    } as unknown as Resolved<typeof client.quizClient.startQuiz>);
    vi.mocked(client.quizClient.startReverseQuiz).mockResolvedValue({
      flashcards: reverseCards,
    } as unknown as Resolved<typeof client.quizClient.startReverseQuiz>);
  });

  it("starts a Standard-only session with only the Standard RPC", async () => {
    // Stale state from an earlier session must not leak into the new one.
    useQuizStore.getState().setQuizType("reverse");
    useQuizStore.getState().submitResult({
      noteId: 9n, entry: "old", answer: "", correct: false, meaning: "", reason: "",
    });
    const user = await openWords();

    await user.click(screen.getByRole("checkbox", { name: /English Phrases/ }));
    await user.click(screen.getByRole("button", { name: "Start" }));

    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/vocabulary"));
    expect(client.quizClient.startQuiz).toHaveBeenCalledTimes(1);
    expect(client.quizClient.startReverseQuiz).not.toHaveBeenCalled();
    const state = useQuizStore.getState();
    expect(state.quizType).toBe("standard");
    expect(state.flashcards.map((c) => c.entry)).toEqual(["break the ice"]);
    expect(state.reverseFlashcards).toEqual([]);
    expect(state.results).toEqual([]);
  });

  it("starts a Reverse-only session with only the Reverse RPC", async () => {
    const user = await openWords();
    await user.click(screen.getByRole("checkbox", { name: /^Standard/ }));
    await user.click(screen.getByRole("checkbox", { name: /^Reverse/ }));

    await user.click(screen.getByRole("checkbox", { name: /English Phrases/ }));
    await user.click(screen.getByRole("button", { name: "Start" }));

    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/vocabulary"));
    expect(client.quizClient.startQuiz).not.toHaveBeenCalled();
    expect(client.quizClient.startReverseQuiz).toHaveBeenCalledWith(
      expect.objectContaining({ excludeStandardDue: false }),
    );
    expect(useQuizStore.getState().quizType).toBe("reverse");
    expect(useQuizStore.getState().flashcards).toEqual([]);
  });

  it("starts a combined session: both RPCs, Reverse without the words Standard asks", async () => {
    const user = await openWords();
    await user.click(screen.getByRole("checkbox", { name: /^Reverse/ }));
    expect(screen.getByText(/A word due both ways is asked once, in Standard/)).toBeInTheDocument();

    await user.click(screen.getByRole("checkbox", { name: /English Phrases/ }));
    await user.click(screen.getByRole("button", { name: "Start" }));

    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/vocabulary"));
    const sections = [{ notebookId: "english-phrases", sectionTitles: [] }];
    expect(client.quizClient.startQuiz).toHaveBeenCalledWith({ notebookSections: sections, includeUnstudied: false });
    // excludeStandardDue keeps a word due both ways out of the Reverse half, so
    // the session never shows a word in one direction and asks it in the other.
    expect(client.quizClient.startReverseQuiz).toHaveBeenCalledWith({
      notebookSections: sections,
      includeUnstudied: false,
      listMissingContext: false,
      excludeStandardDue: true,
    });
    const state = useQuizStore.getState();
    expect(state.quizType).toBe("combined");
    expect(state.flashcards).toHaveLength(1);
    expect(state.reverseFlashcards).toHaveLength(1);
  });

  it("can't start with neither direction selected", async () => {
    const user = await openWords();
    await user.click(screen.getByRole("checkbox", { name: /^Standard/ }));

    expect(screen.getByText("Choose Standard, Reverse, or both.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
    expect(screen.queryByText("English Phrases")).not.toBeInTheDocument();
  });

  it("shows counts for the selected directions, counting a word due both ways once", async () => {
    const user = await openWords();
    const countOf = (name: string) =>
      screen.getByRole("checkbox", { name: new RegExp(name) }).closest("label")!.textContent;

    expect(countOf("English Phrases")).toContain("2");
    expect(countOf("Idioms")).toContain("4");

    await user.click(screen.getByRole("checkbox", { name: /^Reverse/ }));
    expect(countOf("English Phrases")).toMatch(/2$/);
    expect(countOf("Idioms")).toMatch(/5$/);

    await user.click(screen.getByRole("checkbox", { name: /^Standard/ }));
    expect(countOf("English Phrases")).toMatch(/1$/);
    expect(countOf("Idioms")).toMatch(/3$/);

    await user.click(screen.getByRole("checkbox", { name: /^Standard/ }));
    await user.click(screen.getByRole("checkbox", { name: /All notebooks/ }));
    expect(screen.getByText("7 words selected")).toBeInTheDocument();
  });

  it("has no session-target chips, only the notebook picker", async () => {
    await openWords();
    expect(screen.getByText("Select notebooks")).toBeInTheDocument();
    expect(screen.getByRole("checkbox", { name: /All notebooks/ })).toBeInTheDocument();
    expect(screen.getByText("Include unstudied words")).toBeInTheDocument();
    expect(screen.queryByText("Session target")).not.toBeInTheDocument();
    for (const n of ["20", "40", "60"]) {
      expect(screen.queryByRole("button", { name: n })).not.toBeInTheDocument();
    }
    expect(screen.queryByText(/aim for about|today's target/)).not.toBeInTheDocument();
  });

  it("does not start a half session when one direction fails to load", async () => {
    vi.mocked(client.quizClient.startReverseQuiz).mockRejectedValue(new Error("server unavailable"));
    const user = await openWords();
    await user.click(screen.getByRole("checkbox", { name: /^Reverse/ }));
    await user.click(screen.getByRole("checkbox", { name: /English Phrases/ }));
    await user.click(screen.getByRole("button", { name: "Start" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't start the Reverse part: server unavailable",
    );
    expect(pushMock).not.toHaveBeenCalled();
    expect(useQuizStore.getState().flashcards).toEqual([]);
  });

  it("says so instead of starting an empty session", async () => {
    vi.mocked(client.quizClient.startQuiz).mockResolvedValue({
      flashcards: [],
    } as unknown as Resolved<typeof client.quizClient.startQuiz>);
    const user = await openWords();
    await user.click(screen.getByRole("checkbox", { name: /English Phrases/ }));
    await user.click(screen.getByRole("button", { name: "Start" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("No words are due in this selection.");
    expect(pushMock).not.toHaveBeenCalled();
  });
});
