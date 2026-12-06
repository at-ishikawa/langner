import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import QuizHubPage from "./page";
import * as client from "@/lib/client";
import { useQuizStore } from "@/store/quizStore";
import { useRootFamilyStore } from "@/store/rootFamilyStore";

// The real messageForRpcError / messageForActionError, a mocked RPC client.
vi.mock("@/lib/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/client")>()),
  quizClient: {
    getQuizOptions: vi.fn(),
    getRootFamilyOptions: vi.fn(),
    startQuiz: vi.fn(),
    startReverseQuiz: vi.fn(),
    startRootFamilyQuiz: vi.fn(),
    startFreeformQuiz: vi.fn(),
    resumeRootFamily: vi.fn(),
  },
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

// Root families: "idioms" pairs with an etymology notebook of the same id (2
// families due, both in "Unit 1"); "word-roots" has root families but no
// notebook words, so only Roots can ask it.
const rootNotebooks = [
  {
    notebookId: "idioms", name: "Idioms", familyCount: 3, dueFamilyCount: 2, unsortableFamilyCount: 0,
    sections: [{ title: "Unit 1", familyCount: 3, dueFamilyCount: 2 }],
  },
  {
    notebookId: "word-roots", name: "Word Roots", familyCount: 1, dueFamilyCount: 1, unsortableFamilyCount: 0,
    sections: [{ title: "Unit A", familyCount: 1, dueFamilyCount: 1 }],
  },
];
const excludedFamily = {
  key: { notebookId: "idioms", origin: "plimtor", language: "Latin", sense: "" },
  notebookName: "Idioms", meaning: "to fear", englishForms: ["plimt"],
};
const rootRound = {
  families: [{ notebookId: "idioms", origin: "glorbare", language: "Latin", sense: "" }],
  targets: [{ notebookId: "idioms", origin: "glorbare", language: "Latin", sense: "" }],
  words: ["glorbify", "glorpish"], hasNotRelatedGroup: false,
};

const toggle = (user: ReturnType<typeof userEvent.setup>, name: RegExp) =>
  user.click(screen.getByRole("checkbox", { name }));

const countOf = (name: string) =>
  screen.getByRole("checkbox", { name: new RegExp(name) }).closest("label")!.textContent;

// partLabel is the checkbox label of a part, named internally Standard /
// Reverse / Roots.
const partLabel: Record<string, string> = { Standard: "Word → Meaning", Reverse: "Meaning → Word", Roots: "Roots" };

// openWords opens Notebook words with exactly the parts ticked (every part is
// ticked by default).
async function openWords(ticked: string[] = ["Standard"]) {
  const user = userEvent.setup();
  renderPage();
  await waitFor(() => expect(screen.getByText("Notebook words")).toBeInTheDocument());
  await user.click(screen.getByText("Notebook words"));
  for (const part of ["Standard", "Reverse", "Roots"]) {
    const box = screen.getByRole("checkbox", { name: new RegExp(`^${partLabel[part]}`) });
    if ((box as HTMLInputElement).checked !== ticked.includes(part)) await user.click(box);
  }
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
    vi.mocked(client.quizClient.getRootFamilyOptions).mockResolvedValue({
      notebooks: rootNotebooks, excludedFamilies: [excludedFamily],
    } as unknown as Resolved<typeof client.quizClient.getRootFamilyOptions>);
    vi.mocked(client.quizClient.startRootFamilyQuiz).mockResolvedValue({
      rounds: [rootRound],
    } as unknown as Resolved<typeof client.quizClient.startRootFamilyQuiz>);
    window.history.pushState({}, "", "/quiz");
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
    await user.click(screen.getByRole("checkbox", { name: /^Word → Meaning/ }));
    await user.click(screen.getByRole("checkbox", { name: /^Meaning → Word/ }));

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
    await user.click(screen.getByRole("checkbox", { name: /^Meaning → Word/ }));
    expect(screen.getByText(/A word due both ways is asked once, as Word → Meaning/)).toBeInTheDocument();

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
    await user.click(screen.getByRole("checkbox", { name: /^Word → Meaning/ }));

    expect(screen.getByText("Choose at least one: Word → Meaning, Meaning → Word or Roots.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
    expect(screen.queryByText("English Phrases")).not.toBeInTheDocument();
  });

  it("shows counts for the selected directions, counting a word due both ways once", async () => {
    const user = await openWords();
    const countOf = (name: string) =>
      screen.getByRole("checkbox", { name: new RegExp(name) }).closest("label")!.textContent;

    expect(countOf("English Phrases")).toContain("2");
    expect(countOf("Idioms")).toContain("4");

    await user.click(screen.getByRole("checkbox", { name: /^Meaning → Word/ }));
    expect(countOf("English Phrases")).toMatch(/2$/);
    expect(countOf("Idioms")).toMatch(/5$/);

    await user.click(screen.getByRole("checkbox", { name: /^Word → Meaning/ }));
    expect(countOf("English Phrases")).toMatch(/1$/);
    expect(countOf("Idioms")).toMatch(/3$/);

    await user.click(screen.getByRole("checkbox", { name: /^Word → Meaning/ }));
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
    vi.mocked(client.quizClient.startReverseQuiz).mockRejectedValue(new ConnectError("server unavailable", Code.Unavailable));
    const user = await openWords();
    await user.click(screen.getByRole("checkbox", { name: /^Meaning → Word/ }));
    await user.click(screen.getByRole("checkbox", { name: /English Phrases/ }));
    await user.click(screen.getByRole("button", { name: "Start" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't start the Meaning → Word part: server unavailable",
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

describe("QuizHubPage Roots in the Notebook words session", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    useQuizStore.getState().reset();
    useRootFamilyStore.getState().reset();
    pushMock.mockReset();
    window.history.pushState({}, "", "/quiz");
    vi.mocked(client.quizClient.getQuizOptions).mockResolvedValue({
      notebooks: [
        ...mockNotebooks.slice(0, 1),
        {
          ...mockNotebooks[1],
          sections: [
            { title: "Unit 1", reviewCount: 3, reverseReviewCount: 2, combinedReviewCount: 4 },
            { title: "Unit 2", reviewCount: 1, reverseReviewCount: 1, combinedReviewCount: 1 },
          ],
        },
        // The etymology notebook behind "idioms": the vocabulary picker never
        // lists it as its own row.
        { notebookId: "idioms", name: "Idioms roots", kind: "Etymology", vocabularyCount: 0, reviewCount: 0, reverseReviewCount: 0, combinedReviewCount: 0 },
      ],
    } as unknown as Resolved<typeof client.quizClient.getQuizOptions>);
    vi.mocked(client.quizClient.getRootFamilyOptions).mockResolvedValue({
      notebooks: rootNotebooks, excludedFamilies: [excludedFamily],
    } as unknown as Resolved<typeof client.quizClient.getRootFamilyOptions>);
    vi.mocked(client.quizClient.startQuiz).mockResolvedValue({
      flashcards: standardCards,
    } as unknown as Resolved<typeof client.quizClient.startQuiz>);
    vi.mocked(client.quizClient.startReverseQuiz).mockResolvedValue({
      flashcards: reverseCards,
    } as unknown as Resolved<typeof client.quizClient.startReverseQuiz>);
    vi.mocked(client.quizClient.startRootFamilyQuiz).mockResolvedValue({
      rounds: [rootRound],
    } as unknown as Resolved<typeof client.quizClient.startRootFamilyQuiz>);
  });

  it("has no Roots tab: Roots is a part of Notebook words", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText("Notebook words")).toBeInTheDocument());
    expect(screen.getByText("Vocabulary")).toBeInTheDocument();
    expect(screen.getByText("Relearn")).toBeInTheDocument();
    expect(screen.queryByText("Roots")).not.toBeInTheDocument();

    await userEvent.setup().click(screen.getByText("Notebook words"));
    expect(screen.getByText("Sort words by their root and name it")).toBeInTheDocument();
  });

  it("ticks Standard, Reverse and Roots by default and counts all three", async () => {
    renderPage();
    await waitFor(() => expect(screen.getByText("Notebook words")).toBeInTheDocument());
    await userEvent.setup().click(screen.getByText("Notebook words"));
    for (const part of [/^Word → Meaning/, /^Meaning → Word/, /^Roots/]) {
      expect(screen.getByRole("checkbox", { name: part })).toBeChecked();
    }
    expect(screen.getByText("One session asks Meaning → Word, then Word → Meaning, then Roots. A word due both ways is asked once, as Word → Meaning.")).toBeInTheDocument();
    expect(client.quizClient.getRootFamilyOptions).toHaveBeenCalledTimes(1);
    // Idioms: 5 words (Standard + Reverse, a word due both ways once) + 2 root families.
    expect(await screen.findByRole("checkbox", { name: /Word Roots/ })).toBeInTheDocument();
    expect(countOf("Idioms")).toMatch(/7$/);
  });

  it("says how many due root families can't be asked, and only while Roots is ticked", async () => {
    vi.mocked(client.quizClient.getRootFamilyOptions).mockResolvedValue({
      notebooks: [{ ...rootNotebooks[0], unsortableFamilyCount: 1 }, { ...rootNotebooks[1], unsortableFamilyCount: 2 }],
      excludedFamilies: [],
    } as unknown as Resolved<typeof client.quizClient.getRootFamilyOptions>);
    const user = await openWords(["Roots"]);
    const note = await screen.findByText(/3 due root families can.t be asked yet/);
    expect(note).toHaveTextContent("no other root family or look-alike to sort them against.");
    // The unsortable families aren't in the counts.
    expect(countOf("Idioms")).toMatch(/2$/);

    await user.click(screen.getByRole("checkbox", { name: /^Roots/ }));
    expect(screen.queryByText(/can.t be asked yet/)).not.toBeInTheDocument();
  });

  it("has no unsortable note when every due root family can be asked", async () => {
    await openWords(["Roots"]);
    expect(await screen.findByRole("checkbox", { name: /Word Roots/ })).toBeInTheDocument();
    expect(screen.queryByText(/can.t be asked yet/)).not.toBeInTheDocument();
  });

  it("lists notebooks in one order whichever parts are ticked", async () => {
    // The quiz options are most recently studied first; the root options come
    // in their own (alphabetical) order.
    vi.mocked(client.quizClient.getQuizOptions).mockResolvedValue({
      notebooks: [
        { notebookId: "word-roots", name: "Word Roots", kind: "Etymology", vocabularyCount: 0, reviewCount: 0, reverseReviewCount: 0, combinedReviewCount: 0 },
        ...mockNotebooks,
      ],
    } as unknown as Resolved<typeof client.quizClient.getQuizOptions>);
    const rowOrder = () =>
      screen.getAllByRole("checkbox")
        .map((box) => ["Word Roots", "English Phrases", "Idioms"].find((n) => box.closest("label")?.textContent?.includes(n)))
        .filter(Boolean);

    const user = await openWords(["Roots"]);
    await screen.findByRole("checkbox", { name: /Word Roots/ });
    expect(rowOrder()).toEqual(["Word Roots", "Idioms"]);

    await user.click(screen.getByRole("checkbox", { name: /^Word → Meaning/ }));
    expect(rowOrder()).toEqual(["Word Roots", "English Phrases", "Idioms"]);

    await user.click(screen.getByRole("checkbox", { name: /^Roots/ }));
    expect(rowOrder()).toEqual(["English Phrases", "Idioms"]);
  });

  it("opens the old /quiz?tab=roots link as Notebook words with only Roots ticked", async () => {
    window.history.pushState({}, "", "/quiz?tab=roots");
    renderPage();
    const roots = await screen.findByRole("checkbox", { name: /^Roots/ });
    expect(roots).toBeChecked();
    expect(screen.getByRole("checkbox", { name: /^Word → Meaning/ })).not.toBeChecked();
    expect(screen.getByRole("checkbox", { name: /^Meaning → Word/ })).not.toBeChecked();
    expect(client.quizClient.getRootFamilyOptions).toHaveBeenCalledTimes(1);
    // The excluded families stay reachable under the Roots checkbox.
    expect(await screen.findByText("Excluded root families")).toBeInTheDocument();
    expect(screen.getByText("plimtor")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Resume" })).toBeInTheDocument();
  });

  it("starts a Roots-only session with only the Roots RPC, including a notebook that has no words", async () => {
    const user = await openWords();
    await toggle(user, /^Roots/);
    await toggle(user, /^Word → Meaning/);

    // Only notebooks with root families due are listed, counted in roots.
    expect(await screen.findByRole("checkbox", { name: /Word Roots/ })).toBeInTheDocument();
    expect(screen.queryByRole("checkbox", { name: /English Phrases/ })).not.toBeInTheDocument();
    expect(countOf("Idioms")).toMatch(/2$/);
    expect(countOf("Word Roots")).toMatch(/1$/);
    expect(screen.queryByText("Include unstudied words")).not.toBeInTheDocument();

    await toggle(user, /All notebooks/);
    expect(screen.getByText("3 root families selected")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Start" }));

    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/vocabulary"));
    expect(client.quizClient.startQuiz).not.toHaveBeenCalled();
    expect(client.quizClient.startReverseQuiz).not.toHaveBeenCalled();
    expect(client.quizClient.startRootFamilyQuiz).toHaveBeenCalledWith({
      notebookIds: ["idioms", "word-roots"], notebookSections: [],
    });
    expect(useRootFamilyStore.getState().rounds).toEqual([rootRound]);
    expect(useQuizStore.getState().flashcards).toEqual([]);
    expect(useQuizStore.getState().reverseFlashcards).toEqual([]);
  });

  it("starts Roots + Standard: each part gets only the notebooks it has something for", async () => {
    const user = await openWords();
    await toggle(user, /^Roots/);
    expect(await screen.findByRole("checkbox", { name: /Word Roots/ })).toBeInTheDocument();
    // Counts per kind: Standard words, then root families.
    expect(countOf("English Phrases")).toMatch(/2$/);
    expect(countOf("Idioms")).toMatch(/6$/);
    expect(countOf("Word Roots")).toMatch(/1$/);
    expect(screen.getByText("One session asks Word → Meaning, then Roots.")).toBeInTheDocument();

    await toggle(user, /All notebooks/);
    expect(screen.getByText("9 items selected (6 words, 3 root families)")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Start" }));

    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/vocabulary"));
    // "word-roots" has no words, so the Standard start never sees it.
    expect(client.quizClient.startQuiz).toHaveBeenCalledWith({
      notebookSections: [
        { notebookId: "english-phrases", sectionTitles: [] },
        { notebookId: "idioms", sectionTitles: [] },
      ],
      includeUnstudied: false,
    });
    expect(client.quizClient.startReverseQuiz).not.toHaveBeenCalled();
    expect(client.quizClient.startRootFamilyQuiz).toHaveBeenCalledWith({
      notebookIds: ["idioms", "word-roots"], notebookSections: [],
    });
    expect(useQuizStore.getState().quizType).toBe("standard");
    expect(useQuizStore.getState().flashcards).toHaveLength(1);
    expect(useRootFamilyStore.getState().rounds).toHaveLength(1);
  });

  it("starts all three, with section counts and narrowing that include root families", async () => {
    const user = await openWords();
    await toggle(user, /^Meaning → Word/);
    await toggle(user, /^Roots/);
    expect(
      await screen.findByText("One session asks Meaning → Word, then Word → Meaning, then Roots. A word due both ways is asked once, as Word → Meaning."),
    ).toBeInTheDocument();
    expect(countOf("Idioms")).toMatch(/7$/);

    // Narrow Idioms to Unit 1: its words and its root families.
    await user.click(screen.getAllByRole("button", { name: "Show sections" })[0]);
    expect(countOf("Unit 1")).toMatch(/6$/);
    expect(countOf("Unit 2")).toMatch(/1$/);
    await toggle(user, /Unit 1/);
    expect(screen.getByText("6 items selected (4 words, 2 root families)")).toBeInTheDocument();
    await user.click(screen.getByRole("button", { name: "Start" }));

    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/vocabulary"));
    const sections = [{ notebookId: "idioms", sectionTitles: ["Unit 1"] }];
    expect(client.quizClient.startQuiz).toHaveBeenCalledWith({ notebookSections: sections, includeUnstudied: false });
    expect(client.quizClient.startReverseQuiz).toHaveBeenCalledWith(
      expect.objectContaining({ notebookSections: sections, excludeStandardDue: true }),
    );
    expect(client.quizClient.startRootFamilyQuiz).toHaveBeenCalledWith({ notebookIds: ["idioms"], notebookSections: sections });
    expect(useQuizStore.getState().quizType).toBe("combined");
  });

  it("names a Roots part that fails to start, with its code, and starts nothing", async () => {
    vi.mocked(client.quizClient.startRootFamilyQuiz).mockRejectedValue(
      new ConnectError("Couldn't start the root family quiz. (Error RFQ-107)", Code.Internal),
    );
    const user = await openWords();
    await toggle(user, /^Roots/);
    await user.click(await screen.findByRole("checkbox", { name: /Word Roots/ }));
    await toggle(user, /Idioms/);
    await user.click(screen.getByRole("button", { name: "Start" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't start the Roots part: Couldn't start the root family quiz. (Error RFQ-107)",
    );
    expect(pushMock).not.toHaveBeenCalled();
    expect(useQuizStore.getState().flashcards).toEqual([]);
    expect(useRootFamilyStore.getState().rounds).toEqual([]);
  });

  it("refuses Roots rounds without targets (a server older than the app), with its code", async () => {
    vi.mocked(client.quizClient.startRootFamilyQuiz).mockResolvedValue({
      rounds: [{ ...rootRound, targets: [] }],
    } as unknown as Resolved<typeof client.quizClient.startRootFamilyQuiz>);
    const user = await openWords(["Roots"]);
    await user.click(await screen.findByRole("checkbox", { name: /Idioms/ }));
    await user.click(screen.getByRole("button", { name: "Start" }));
    expect(await screen.findByText(/server is older than this app.*\(Error RFQ-119\)/)).toBeInTheDocument();
    expect(pushMock).not.toHaveBeenCalled();
    expect(useRootFamilyStore.getState().rounds).toEqual([]);
  });

  it("blocks a session with Roots when the root families can't load, and says why", async () => {
    vi.mocked(client.quizClient.getRootFamilyOptions).mockRejectedValue(
      new ConnectError("Couldn't load the root families. (Error RFQ-106)", Code.Internal),
    );
    const user = await openWords();
    await toggle(user, /^Roots/);
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load the root families. (Error RFQ-106)");
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
  });
});

describe("QuizHubPage Roots count is what the session saves", () => {
  // The server's rounds per notebook: each round's targets are the due
  // families it saves; the other families are uncounted companions. Their
  // targets add up to the options' due counts (idioms 2, word-roots 1).
  const key = (notebookId: string, origin: string) => ({ notebookId, origin, language: "Latin", sense: "" });
  const roundsOf: Record<string, unknown[]> = {
    idioms: [{
      families: [key("idioms", "glorbare"), key("idioms", "vexanare"), key("idioms", "plimtor")],
      targets: [key("idioms", "glorbare"), key("idioms", "vexanare")],
      words: [], hasNotRelatedGroup: false,
    }],
    "word-roots": [{
      families: [key("word-roots", "dravare"), key("idioms", "glorbare")],
      targets: [key("word-roots", "dravare")],
      words: [], hasNotRelatedGroup: false,
    }],
  };

  beforeEach(() => {
    vi.clearAllMocks();
    useQuizStore.getState().reset();
    useRootFamilyStore.getState().reset();
    pushMock.mockReset();
    window.history.pushState({}, "", "/quiz");
    vi.mocked(client.quizClient.getQuizOptions).mockResolvedValue({
      notebooks: mockNotebooks,
    } as unknown as Resolved<typeof client.quizClient.getQuizOptions>);
    vi.mocked(client.quizClient.getRootFamilyOptions).mockResolvedValue({
      notebooks: rootNotebooks, excludedFamilies: [],
    } as unknown as Resolved<typeof client.quizClient.getRootFamilyOptions>);
    vi.mocked(client.quizClient.startRootFamilyQuiz).mockImplementation((async (req: { notebookIds: string[] }) => ({
      rounds: req.notebookIds.flatMap((id) => roundsOf[id]),
    })) as unknown as typeof client.quizClient.startRootFamilyQuiz);
  });

  for (const selection of [["Idioms"], ["Word Roots"], ["Idioms", "Word Roots"]]) {
    it(`counts the targets, not the companions: ${selection.join(" + ")}`, async () => {
      const user = await openWords(["Roots"]);
      for (const name of selection) {
        await user.click(await screen.findByRole("checkbox", { name: new RegExp(name) }));
      }
      const shown = Number(/^(\d+) root famil/.exec(screen.getByText(/root famil(y|ies) selected$/).textContent!)![1]);
      await user.click(screen.getByRole("button", { name: "Start" }));
      await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/vocabulary"));

      const rounds = useRootFamilyStore.getState().rounds;
      const targets = rounds.reduce((n, r) => n + r.targets.length, 0);
      const families = rounds.reduce((n, r) => n + r.families.length, 0);
      expect(shown).toBe(targets);
      expect(families).toBeGreaterThan(targets);
    });
  }
});
