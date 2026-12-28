import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import NotebookDetailPage from "./page";
import * as client from "@/lib/client";

vi.mock("@/lib/client", () => ({
  notebookClient: {
    getNotebookDetail: vi.fn(),
    exportNotebookPDF: vi.fn(),
    getEtymologyNotebook: vi.fn(),
  },
  quizClient: {
    skipWord: vi.fn(),
    resumeWord: vi.fn(),
    getQuizOptions: vi.fn().mockResolvedValue({ notebooks: [] }),
    getPronunciation: vi.fn(),
  },
  QuizType: {
    UNSPECIFIED: 0,
    STANDARD: 1,
    REVERSE: 2,
    FREEFORM: 3,
    ETYMOLOGY_ORIGIN: 4,
    RELEARN: 7,
    GRAMMAR: 8,
  },
}));

vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: vi.fn() }),
  useParams: () => ({ id: "nb-1" }),
  useSearchParams: () => new URLSearchParams(),
}));

function renderPage() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <NotebookDetailPage />
    </ChakraProvider>,
  );
}

const mockStoryNotebook = {
  notebookId: "nb-1",
  name: "Vocabulary Notebook",
  totalWordCount: 2,
  stories: [
    {
      event: "Episode One",
      metadata: { series: "Test Series", season: 1, episode: 1 },
      date: "2025-01-15",
      scenes: [
        {
          title: "Opening Scene",
          statements: [],
          conversations: [
            { speaker: "Alice", quote: "I need to {{ break the ice }} at this party." },
          ],
          definitions: [
            {
              expression: "break the ice",
              definition: "",
              meaning: "to initiate social interaction",
              partOfSpeech: "idiom",
              pronunciation: "",
              examples: ["She told a joke to break the ice."],
              synonyms: ["warm up"],
              antonyms: [],
              learningStatus: "understood",
              learnedLogs: [
                { status: "understood", learnedAt: "2025-01-10", quality: 4, responseTimeMs: 3000n, quizType: "notebook", intervalDays: 7 },
              ],
              nextReviewDate: "2025-01-17",
            },
            {
              expression: "lose one's temper",
              definition: "",
              meaning: "to become angry",
              partOfSpeech: "idiom",
              pronunciation: "",
              examples: [],
              synonyms: [],
              antonyms: [],
              learningStatus: "misunderstood",
              learnedLogs: [],
              nextReviewDate: "",
            },
          ],
        },
      ],
    },
  ],
};

// Flashcard-style: single scene with no title
const mockFlashcardNotebook = {
  notebookId: "nb-2",
  name: "Vocab Cards",
  totalWordCount: 2,
  stories: [
    {
      event: "English Vocabulary",
      metadata: { series: "", season: 0, episode: 0 },
      date: "",
      scenes: [
        {
          title: "",
          statements: [],
          conversations: [],
          definitions: [
            {
              expression: "serendipity",
              definition: "",
              meaning: "a happy accident",
              partOfSpeech: "noun",
              pronunciation: "/ˌserənˈdɪpəti/",
              examples: [],
              synonyms: [],
              antonyms: [],
              learningStatus: "usable",
              learnedLogs: [],
              nextReviewDate: "",
            },
          ],
        },
      ],
    },
  ],
};

describe("NotebookDetailPage — story list", () => {
  beforeEach(() => vi.clearAllMocks());

  it("renders notebook header and story list", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockStoryNotebook);
    renderPage();
    await waitFor(() => {
      expect(screen.getByText("Vocabulary Notebook")).toBeInTheDocument();
      expect(screen.getAllByText("2 words").length).toBeGreaterThan(0);
      expect(screen.getByText("Episode One")).toBeInTheDocument();
      // story detail not visible yet
      expect(screen.queryByText("Opening Scene")).not.toBeInTheDocument();
    });
  });

  it("shows story metadata in list row", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockStoryNotebook);
    renderPage();
    await waitFor(() => {
      expect(screen.getByText("Test Series S01E01")).toBeInTheDocument();
    });
  });

  it("filters hides stories with no matching words", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue({
      ...mockStoryNotebook,
      stories: [
        mockStoryNotebook.stories[0],
        {
          event: "Episode Two",
          metadata: { series: "Test Series", season: 1, episode: 2 },
          date: "",
          scenes: [{
            title: "Scene",
            statements: [],
            conversations: [],
            definitions: [{
              expression: "look forward to",
              definition: "",
              meaning: "to anticipate with pleasure",
              partOfSpeech: "",
              pronunciation: "",
              examples: [],
              synonyms: [],
              antonyms: [],
              learningStatus: "intuitive",
              learnedLogs: [],
              nextReviewDate: "",
            }],
          }],
        },
      ],
    });
    renderPage();
    await waitFor(() => expect(screen.getByText("Episode One")).toBeInTheDocument());

    fireEvent.change(screen.getByRole("combobox"), { target: { value: "misunderstood" } });

    await waitFor(() => {
      expect(screen.getByText("Episode One")).toBeInTheDocument();
      expect(screen.queryByText("Episode Two")).not.toBeInTheDocument();
    });
  });

  it("shows empty state when filter matches nothing", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockStoryNotebook);
    renderPage();
    await waitFor(() => expect(screen.getByText("Episode One")).toBeInTheDocument());

    fireEvent.change(screen.getByRole("combobox"), { target: { value: "intuitive" } });

    await waitFor(() => {
      expect(screen.getByText("No words match the selected filter.")).toBeInTheDocument();
    });
  });

  it("shows error message when API fails", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockRejectedValue(new Error("network error"));
    renderPage();
    await waitFor(() => {
      expect(screen.getByText("Failed to load notebook")).toBeInTheDocument();
    });
  });

  it("has Export PDF button", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockStoryNotebook);
    renderPage();
    await waitFor(() => expect(screen.getByText("Export PDF")).toBeInTheDocument());
  });

  it("has back to Learn link", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockStoryNotebook);
    renderPage();
    await waitFor(() => {
      const link = screen.getByText("← Back to Learn").closest("a");
      expect(link).toHaveAttribute("href", "/learn");
    });
  });
});

describe("NotebookDetailPage — story detail (story notebook)", () => {
  beforeEach(() => vi.clearAllMocks());

  async function openStory() {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockStoryNotebook);
    renderPage();
    await waitFor(() => expect(screen.getByText("Episode One")).toBeInTheDocument());
    fireEvent.click(screen.getByText("Episode One"));
  }

  it("navigates into story and shows scene list", async () => {
    await openStory();
    await waitFor(() => {
      expect(screen.getByText("Opening Scene")).toBeInTheDocument();
      // words not yet visible (scene collapsed)
      expect(screen.queryByText("to initiate social interaction")).not.toBeInTheDocument();
    });
  });

  it("back button returns to story list", async () => {
    await openStory();
    await waitFor(() => expect(screen.getByText("Opening Scene")).toBeInTheDocument());

    fireEvent.click(screen.getByText("← Vocabulary Notebook"));

    await waitFor(() => {
      expect(screen.getByText("Episode One")).toBeInTheDocument();
      expect(screen.queryByText("Opening Scene")).not.toBeInTheDocument();
    });
  });

  it("expands scene to show conversations and word cards", async () => {
    await openStory();
    await waitFor(() => expect(screen.getByText("Opening Scene")).toBeInTheDocument());
    fireEvent.click(screen.getByText("Opening Scene"));

    await waitFor(() => {
      expect(screen.getByText("Alice:")).toBeInTheDocument();
      expect(screen.getAllByText("break the ice").length).toBeGreaterThan(0);
      expect(screen.getByText("to initiate social interaction")).toBeInTheDocument();
    });
  });

  it("renders highlighted expression in conversation quote", async () => {
    await openStory();
    await waitFor(() => expect(screen.getByText("Opening Scene")).toBeInTheDocument());
    fireEvent.click(screen.getByText("Opening Scene"));

    await waitFor(() => {
      const highlighted = screen.getByText("break the ice", { selector: "span" });
      expect(highlighted).toBeInTheDocument();
    });
  });

  it("expands word card to show learning history", async () => {
    await openStory();
    await waitFor(() => expect(screen.getByText("Opening Scene")).toBeInTheDocument());
    fireEvent.click(screen.getByText("Opening Scene"));
    await waitFor(() => expect(screen.getAllByText("break the ice").length).toBeGreaterThan(0));

    const expressions = screen.getAllByText("break the ice");
    const cardExpression = expressions.find((el) => el.tagName === "P");
    fireEvent.click(cardExpression!);

    await waitFor(() => {
      expect(screen.getByText("Learning History:")).toBeInTheDocument();
      expect(screen.getByText("2025-01-10")).toBeInTheDocument();
      expect(screen.getByText("idiom")).toBeInTheDocument();
    });
  });
});

describe("NotebookDetailPage — filtered word counts", () => {
  beforeEach(() => vi.clearAllMocks());

  const notebookWithSkipped = {
    notebookId: "nb-1",
    name: "Business English",
    totalWordCount: 3,
    stories: [
      {
        event: "Lesson 1",
        metadata: { series: "", season: 0, episode: 0 },
        date: "",
        scenes: [
          {
            title: "Scene A",
            statements: [],
            conversations: [],
            definitions: [
              {
                expression: "break the ice",
                definition: "",
                meaning: "to initiate social interaction",
                partOfSpeech: "idiom",
                pronunciation: "",
                examples: [],
                synonyms: [],
                antonyms: [],
                learningStatus: "understood",
                learnedLogs: [],
                  nextReviewDate: "",
                isSkipped: true,
              },
              {
                expression: "lose one's temper",
                definition: "",
                meaning: "to become angry",
                partOfSpeech: "idiom",
                pronunciation: "",
                examples: [],
                synonyms: [],
                antonyms: [],
                learningStatus: "misunderstood",
                learnedLogs: [],
                  nextReviewDate: "",
                isSkipped: false,
              },
              {
                expression: "call it a day",
                definition: "",
                meaning: "to stop working",
                partOfSpeech: "idiom",
                pronunciation: "",
                examples: [],
                synonyms: [],
                antonyms: [],
                learningStatus: "understood",
                learnedLogs: [],
                  nextReviewDate: "",
                isSkipped: false,
              },
            ],
          },
        ],
      },
    ],
  };

  it("shows total word count when no filter is active", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(notebookWithSkipped);
    renderPage();
    await waitFor(() => {
      expect(screen.getAllByText("3 words").length).toBeGreaterThan(0);
    });
  });

  it("shows filtered word count in header when filter is active", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(notebookWithSkipped);
    renderPage();
    await waitFor(() => expect(screen.getByText("Business English")).toBeInTheDocument());

    fireEvent.change(screen.getByRole("combobox"), { target: { value: "skipped" } });

    await waitFor(() => {
      // Header and story row both show "1 words" (filtered count only)
      expect(screen.getAllByText("1 words").length).toBeGreaterThan(0);
      // Should NOT show ratio format like "1/3"
      const allText = document.body.textContent ?? "";
      expect(allText).not.toContain("1/3");
    });
  });

  it("shows filtered word count per story when filter is active", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(notebookWithSkipped);
    renderPage();
    await waitFor(() => expect(screen.getByText("Lesson 1")).toBeInTheDocument());

    fireEvent.change(screen.getByRole("combobox"), { target: { value: "skipped" } });

    await waitFor(() => {
      // Should show "1 words" (filtered count only), not "1/3 words"
      const wordsCounts = screen.getAllByText(/words/);
      const hasFilteredOnly = wordsCounts.some((el) => el.textContent === "1 words");
      expect(hasFilteredOnly).toBe(true);
      const hasRatio = wordsCounts.some((el) => el.textContent?.includes("/3"));
      expect(hasRatio).toBe(false);
    });
  });

  it("shows filtered word count per scene when filter is active", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(notebookWithSkipped);
    renderPage();
    await waitFor(() => expect(screen.getByText("Lesson 1")).toBeInTheDocument());

    fireEvent.click(screen.getByText("Lesson 1"));

    await waitFor(() => expect(screen.getByText("Scene A")).toBeInTheDocument());

    fireEvent.change(screen.getByRole("combobox"), { target: { value: "skipped" } });

    await waitFor(() => {
      const wordsCounts = screen.getAllByText(/words/);
      const hasFilteredOnly = wordsCounts.some((el) => el.textContent === "1 words");
      expect(hasFilteredOnly).toBe(true);
      const hasRatio = wordsCounts.some((el) => el.textContent?.includes("/3"));
      expect(hasRatio).toBe(false);
    });
  });
});

describe("NotebookDetailPage — story detail (flashcard notebook)", () => {
  beforeEach(() => vi.clearAllMocks());

  async function openFlashcardStory() {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockFlashcardNotebook);
    renderPage();
    await waitFor(() => expect(screen.getByText("English Vocabulary")).toBeInTheDocument());
    fireEvent.click(screen.getByText("English Vocabulary"));
  }

  it("shows words directly without a scene level", async () => {
    await openFlashcardStory();
    await waitFor(() => {
      // no scene row shown
      expect(screen.queryByText("—")).not.toBeInTheDocument();
      // words shown directly
      expect(screen.getByText("serendipity")).toBeInTheDocument();
      expect(screen.getByText("a happy accident")).toBeInTheDocument();
    });
  });
});

describe("NotebookDetailPage — word origins", () => {
  beforeEach(() => vi.clearAllMocks());

  // quiz-ui-invariants U4: a word card's origin chips offer each root's
  // pronunciation (beside the chip's link, so a tap doesn't navigate), not
  // a prefix's.
  it("offers a pronunciation beside each root chip of a word's origins", async () => {
    vi.mocked(client.quizClient.getQuizOptions).mockResolvedValueOnce({
      notebooks: [{ notebookId: "etym-1", name: "Roots", kind: "Etymology" }],
    } as never);
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue({
      definitions: [
        {
          expression: "serendipity",
          notebookName: "Vocab Cards",
          originParts: [
            { origin: "sub", type: "prefix", language: "Latin", meaning: "under" },
            { origin: "facere", type: "root", language: "Latin", meaning: "to make" },
          ],
        },
      ],
    } as never);
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockFlashcardNotebook as never);
    renderPage();
    await waitFor(() => expect(screen.getByText("English Vocabulary")).toBeInTheDocument());
    fireEvent.click(screen.getByText("English Vocabulary"));

    const button = await screen.findByRole("button", { name: "Play Latin pronunciation of facere" });
    expect(button.closest("a")).toBeNull();
    expect(screen.getByText("facere").closest("a")).toHaveAttribute("href", "/notebooks/etymology/etym-1?origin=facere");
    expect(screen.queryByRole("button", { name: /pronunciation of sub$/ })).not.toBeInTheDocument();
  });
});

describe("NotebookDetailPage — sources and license", () => {
  beforeEach(() => vi.clearAllMocks());

  const beta = { sourceId: "beta", name: "Beta Sentences", license: "CC BY 2.0 FR", link: "https://beta.example.org/s/1" };
  const alpha = { sourceId: "alpha", name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/keep%20the%20kettle%20warm" };
  const sourcedNotebook = {
    notebookId: "nb-3",
    name: "Open Words",
    totalWordCount: 1,
    license: "CC BY-SA 4.0",
    licenseUrl: "https://creativecommons.org/licenses/by-sa/4.0/",
    sources: [
      { id: "alpha", name: "Alpha Dictionary", url: "https://alpha.example.org/", license: "CC BY-SA 4.0", licenseUrl: "" },
      { id: "beta", name: "Beta Sentences", url: "https://beta.example.org/", license: "CC BY 2.0 FR", licenseUrl: "" },
    ],
    stories: [
      {
        event: "Kitchen idioms",
        metadata: { series: "", season: 0, episode: 0 },
        date: "",
        scenes: [
          {
            title: "",
            statements: [],
            conversations: [],
            definitions: [
              {
                expression: "keep the kettle warm",
                definition: "",
                meaning: "to stay ready for something that may happen soon",
                partOfSpeech: "",
                pronunciation: "",
                examples: ["We kept the kettle warm all week.", "Mira keeps the kettle warm."],
                exampleDetails: [
                  { text: "We kept the kettle warm all week.", highlight: "", source: beta },
                  { text: "Mira keeps the kettle warm.", highlight: "" },
                ],
                fieldSources: { meaning: alpha },
                synonyms: [],
                antonyms: [],
                learningStatus: "",
                learnedLogs: [],
                nextReviewDate: "",
              },
            ],
          },
        ],
      },
    ],
  };

  it("shows each example's source under it, the meaning's source, and the footer", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(sourcedNotebook as never);
    renderPage();
    await waitFor(() => expect(screen.getByText("Kitchen idioms")).toBeInTheDocument());

    // The story list carries the footer for every viewer.
    const footer = screen.getByTestId("sources-footer");
    expect(footer).toHaveTextContent("This notebook is licensed under CC BY-SA 4.0.");
    expect(footer).toHaveTextContent("Alpha Dictionary · CC BY-SA 4.0");
    expect(footer).toHaveTextContent("Beta Sentences · CC BY 2.0 FR");

    fireEvent.click(screen.getByText("Kitchen idioms"));
    const meaningSource = await screen.findByTestId("field-source");
    expect(meaningSource).toHaveTextContent("Source: Alpha Dictionary");
    expect(meaningSource.querySelector("a")).toHaveAttribute("href", alpha.link);
    expect(screen.getByTestId("sources-footer")).toBeInTheDocument();

    fireEvent.click(screen.getByText("keep the kettle warm"));
    const lines = await screen.findAllByTestId("example-attribution");
    expect(lines).toHaveLength(1);
    expect(lines[0]).toHaveTextContent("— Beta Sentences · CC BY 2.0 FR");
    expect(lines[0].querySelector("a")).toHaveAttribute("href", beta.link);
    // The attribution sits right under its own example.
    const sourced = screen.getByText("We kept the kettle warm all week.");
    expect(sourced.parentElement).toContainElement(lines[0]);
    expect(screen.getByText("Mira keeps the kettle warm.").parentElement).not.toContainElement(lines[0]);
  });

  it("renders a notebook without sources exactly as before", async () => {
    vi.mocked(client.notebookClient.getNotebookDetail).mockResolvedValue(mockStoryNotebook);
    renderPage();
    await waitFor(() => expect(screen.getByText("Episode One")).toBeInTheDocument());
    expect(screen.queryByTestId("sources-footer")).not.toBeInTheDocument();
    fireEvent.click(screen.getByText("Episode One"));
    fireEvent.click(await screen.findByText("Opening Scene"));
    await waitFor(() => expect(screen.getAllByText("break the ice").length).toBeGreaterThan(0));
    fireEvent.click(screen.getAllByText("break the ice").find((el) => el.tagName === "P")!);
    await screen.findByText("She told a joke to break the ice.");
    expect(screen.queryByTestId("example-attribution")).not.toBeInTheDocument();
    expect(screen.queryByTestId("field-source")).not.toBeInTheDocument();
  });
});
