import { describe, it, expect, vi, beforeEach, afterEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import EtymologyNotebookPage from "./page";
import * as client from "@/lib/client";

vi.mock("@/lib/client", () => ({
  notebookClient: {
    getEtymologyNotebook: vi.fn(),
  },
  quizClient: {
    getPronunciation: vi.fn(),
    listExcludedRootFamilies: vi.fn(() => Promise.resolve({ families: [], totalCount: 0 })),
    resumeRootFamily: vi.fn(),
  },
  messageForActionError: (_err: unknown, fallback: string) => fallback,
}));

const mockPush = vi.fn();
let mockSearchParams = new URLSearchParams();
vi.mock("next/navigation", () => ({
  useRouter: () => ({ push: mockPush }),
  useParams: () => ({ id: "etym-1" }),
  useSearchParams: () => mockSearchParams,
}));

function renderPage() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <EtymologyNotebookPage />
    </ChakraProvider>,
  );
}

function renderPageDark() {
  document.documentElement.classList.add("dark");
  document.documentElement.setAttribute("data-theme", "dark");
  return renderPage();
}

const mockEtymologyResponse = {
  origins: [
    {
      origin: "graph",
      type: "root",
      language: "Greek",
      meaning: "to write",
      wordCount: 4,
      sessionTitle: "Chapter 1: Writing",
    },
    {
      origin: "tele",
      type: "prefix",
      language: "Greek",
      meaning: "far",
      wordCount: 3,
      sessionTitle: "Chapter 1: Writing",
    },
    {
      origin: "scrib",
      type: "root",
      language: "Latin",
      meaning: "to write",
      wordCount: 2,
      sessionTitle: "Chapter 2: Motion",
    },
  ],
  definitions: [
    {
      expression: "telegraph",
      meaning: "a system for transmitting messages over long distances",
      partOfSpeech: "noun",
      note: "",
      originParts: [
        { origin: "tele", type: "prefix", language: "Greek", meaning: "far", wordCount: 3 },
        { origin: "graph", type: "root", language: "Greek", meaning: "to write", wordCount: 4 },
      ],
      notebookName: "vocabulary",
    },
    {
      expression: "autograph",
      meaning: "a person's own signature",
      partOfSpeech: "noun",
      note: "",
      originParts: [
        { origin: "auto", type: "prefix", language: "Greek", meaning: "self", wordCount: 2 },
        { origin: "graph", type: "root", language: "Greek", meaning: "to write", wordCount: 4 },
      ],
      notebookName: "vocabulary",
    },
    {
      expression: "describe",
      meaning: "to give an account of something",
      partOfSpeech: "verb",
      note: "",
      originParts: [
        { origin: "de", type: "prefix", language: "Latin", meaning: "down", wordCount: 1 },
        { origin: "scrib", type: "root", language: "Latin", meaning: "to write", wordCount: 2 },
      ],
      notebookName: "vocabulary",
    },
  ],
  meaningGroups: [
    {
      meaning: "to write",
      origins: [
        { origin: "graph", type: "root", language: "Greek", meaning: "to write", wordCount: 4 },
        { origin: "scrib", type: "root", language: "Latin", meaning: "to write", wordCount: 2 },
      ],
    },
    {
      meaning: "far",
      origins: [
        { origin: "tele", type: "prefix", language: "Greek", meaning: "far", wordCount: 3 },
      ],
    },
  ],
  originCount: 3,
  definitionCount: 3,
};

describe("EtymologyNotebookPage - Origin List", () => {
  beforeEach(() => vi.clearAllMocks());

  afterEach(() => {
    document.documentElement.classList.remove("dark");
    document.documentElement.removeAttribute("data-theme");
  });

  it("renders origin list with back link and title", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => {
      expect(screen.getByText("Word roots")).toBeInTheDocument();
      expect(screen.getByText("< Learn")).toBeInTheDocument();
    });
    const backLink = screen.getByText("< Learn").closest("a");
    expect(backLink).toHaveAttribute("href", "/learn");
  });

  it("renders origin cards with type and language badges", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => {
      expect(screen.getByText("graph")).toBeInTheDocument();
      expect(screen.getByText("tele")).toBeInTheDocument();
      expect(screen.getByText("scrib")).toBeInTheDocument();
    });
    // Type badges
    expect(screen.getAllByText("root").length).toBeGreaterThan(0);
    expect(screen.getAllByText("prefix").length).toBeGreaterThan(0);
    // Language badges
    expect(screen.getAllByText("Greek").length).toBeGreaterThan(0);
    expect(screen.getAllByText("Latin").length).toBeGreaterThan(0);
    // Word counts
    expect(screen.getByText("4 words")).toBeInTheDocument();
    expect(screen.getByText("3 words")).toBeInTheDocument();
    expect(screen.getByText("2 words")).toBeInTheDocument();
  });

  it("groups origins under prominent section headings", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => {
      // Sections render as real headings (prominent), not faint captions,
      // and carry the source-book section title plus an origin count.
      expect(
        screen.getByRole("heading", { name: /Chapter 1: Writing/ }),
      ).toBeInTheDocument();
      expect(
        screen.getByRole("heading", { name: /Chapter 2: Motion/ }),
      ).toBeInTheDocument();
    });
    // Origins still render under their sections.
    expect(screen.getByText("graph")).toBeInTheDocument();
    expect(screen.getByText("tele")).toBeInTheDocument();
    expect(screen.getByText("scrib")).toBeInTheDocument();
  });

  it("drops sections with no matching origins when searching", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() =>
      expect(screen.getByRole("heading", { name: /Chapter 1: Writing/ })).toBeInTheDocument(),
    );

    fireEvent.change(screen.getByPlaceholderText("Search origins or meanings..."), {
      target: { value: "tele" },
    });

    await waitFor(() => {
      // Only the section that still has a matching origin remains.
      expect(screen.getByRole("heading", { name: /Chapter 1: Writing/ })).toBeInTheDocument();
      expect(screen.queryByRole("heading", { name: /Chapter 2: Motion/ })).not.toBeInTheDocument();
      expect(screen.getByText("tele")).toBeInTheDocument();
      expect(screen.queryByText("scrib")).not.toBeInTheDocument();
    });
  });

  it("renders summary footer with origin and word counts", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => {
      expect(screen.getByText(/3 origins .* 3 words/)).toBeInTheDocument();
    });
  });

  it("filters origins by search text", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => expect(screen.getByText("graph")).toBeInTheDocument());

    fireEvent.change(screen.getByPlaceholderText("Search origins or meanings..."), {
      target: { value: "tele" },
    });

    await waitFor(() => {
      expect(screen.getByText("tele")).toBeInTheDocument();
      expect(screen.queryByText("graph")).not.toBeInTheDocument();
      expect(screen.queryByText("scrib")).not.toBeInTheDocument();
    });
  });

  it("shows empty state when search matches nothing", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => expect(screen.getByText("graph")).toBeInTheDocument());

    fireEvent.change(screen.getByPlaceholderText("Search origins or meanings..."), {
      target: { value: "nonexistent" },
    });

    await waitFor(() => {
      expect(screen.getByText("No origins match your search.")).toBeInTheDocument();
    });
  });

  it("shows error message when API fails", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockRejectedValue(new Error("network error"));
    renderPage();
    await waitFor(() => {
      expect(screen.getByText("Failed to load etymology notebook")).toBeInTheDocument();
    });
  });

  it("renders origin list in dark mode without errors", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPageDark();
    await waitFor(() => {
      expect(screen.getByText("Word roots")).toBeInTheDocument();
      expect(screen.getByText("graph")).toBeInTheDocument();
      expect(screen.getByText("tele")).toBeInTheDocument();
    });
  });
});

describe("EtymologyNotebookPage - By Meaning tab", () => {
  beforeEach(() => vi.clearAllMocks());

  it("switches to By Meaning tab and shows grouped origins", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => expect(screen.getByText("graph")).toBeInTheDocument());

    fireEvent.click(screen.getByText("By Meaning"));

    await waitFor(() => {
      // Meaning headings are quoted
      expect(screen.getByText(/to write/)).toBeInTheDocument();
      expect(screen.getByText(/far/)).toBeInTheDocument();
    });
  });
});

// quiz-ui-invariants U4: every place the browse page shows a root offers its
// pronunciation (roots only — prefixes and suffixes get none).
describe("EtymologyNotebookPage - root pronunciation", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockPush.mockClear();
  });

  const buttons = () => screen.queryAllByTestId("root-pronounce").map((b) => b.getAttribute("aria-label"));

  it("offers each root's pronunciation on the origin list and the By Meaning list", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse as never);
    renderPage();
    await waitFor(() => expect(screen.getByText("graph")).toBeInTheDocument());
    expect(buttons()).toEqual(["Play Greek pronunciation of graph", "Play Latin pronunciation of scrib"]);

    fireEvent.click(screen.getByText("By Meaning"));
    await waitFor(() => expect(screen.getByText(/far/)).toBeInTheDocument());
    expect(buttons()).toEqual(["Play Greek pronunciation of graph", "Play Latin pronunciation of scrib"]);
  });

  it("plays a root without opening its origin card", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse as never);
    vi.mocked(client.quizClient.getPronunciation).mockRejectedValue(new Error("offline"));
    renderPage();
    await waitFor(() => expect(screen.getByText("graph")).toBeInTheDocument());

    fireEvent.click(screen.getByRole("button", { name: "Play Greek pronunciation of graph" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't play this pronunciation.");
    expect(client.quizClient.getPronunciation).toHaveBeenCalledWith({ language: "Greek", text: "graph" });
    expect(mockPush).not.toHaveBeenCalled();
  });

  it("offers the root's pronunciation on its detail page and on the other roots of its words", async () => {
    mockSearchParams = new URLSearchParams("origin=scrib");
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue({
      ...mockEtymologyResponse,
      definitions: [
        ...mockEtymologyResponse.definitions,
        {
          expression: "scribograph",
          meaning: "an invented word",
          partOfSpeech: "noun",
          note: "",
          originParts: [
            { origin: "scrib", type: "root", language: "Latin", meaning: "to write", wordCount: 2 },
            { origin: "graph", type: "root", language: "Greek", meaning: "to write", wordCount: 4 },
          ],
          notebookName: "vocabulary",
        },
      ],
    } as never);
    renderPage();
    await waitFor(() => expect(screen.getByText("Origin Detail")).toBeInTheDocument());
    // The header's scrib, and graph in scribograph's breakdown; the current
    // root in a breakdown and the prefix "de" get none.
    expect(buttons()).toEqual(["Play Latin pronunciation of scrib", "Play Greek pronunciation of graph"]);
    mockSearchParams = new URLSearchParams();
  });
});

describe("EtymologyNotebookPage - Origin Detail", () => {
  beforeEach(() => {
    vi.clearAllMocks();
    mockPush.mockClear();
  });

  it("navigates to origin detail when clicking an origin", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => expect(screen.getByText("graph")).toBeInTheDocument());

    fireEvent.click(screen.getByText("graph"));

    expect(mockPush).toHaveBeenCalledWith("/notebooks/etymology/etym-1?origin=graph");
  });

  it("shows origin detail view when origin is in URL", async () => {
    mockSearchParams = new URLSearchParams("origin=graph");
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();

    await waitFor(() => {
      expect(screen.getByText("Origin Detail")).toBeInTheDocument();
      expect(screen.getByText("< Origin List")).toBeInTheDocument();
      expect(screen.getByText("to write")).toBeInTheDocument();
      expect(screen.getByText("telegraph")).toBeInTheDocument();
      expect(screen.getByText("autograph")).toBeInTheDocument();
    });
    mockSearchParams = new URLSearchParams();
  });

  it("navigates back to origin list when clicking back", async () => {
    mockSearchParams = new URLSearchParams("origin=graph");
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => expect(screen.getByText("Origin Detail")).toBeInTheDocument());

    fireEvent.click(screen.getByText("< Origin List"));
    expect(mockPush).toHaveBeenCalledWith("/notebooks/etymology/etym-1");
    mockSearchParams = new URLSearchParams();
  });

  it("navigates to another origin via word breakdown link", async () => {
    mockSearchParams = new URLSearchParams("origin=graph");
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse);
    renderPage();
    await waitFor(() => expect(screen.getByText("telegraph")).toBeInTheDocument());

    const teleLink = screen.getByText("tele");
    fireEvent.click(teleLink);

    expect(mockPush).toHaveBeenCalledWith("/notebooks/etymology/etym-1?origin=tele");
    mockSearchParams = new URLSearchParams();
  });
});

describe("EtymologyNotebookPage - excluded roots", () => {
  beforeEach(() => vi.clearAllMocks());

  it("lists the notebook's roots excluded from the Roots quiz, to resume", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse as never);
    vi.mocked(client.quizClient.listExcludedRootFamilies).mockResolvedValueOnce({
      families: [{ key: { notebookId: "etym-1", origin: "scrib", language: "Latin", sense: "" }, notebookName: "", meaning: "to write", englishForms: [] }],
      totalCount: 1,
    } as never);
    renderPage();

    expect(await screen.findByText("Excluded from the Roots quiz (1)")).toBeInTheDocument();
    expect(client.quizClient.listExcludedRootFamilies).toHaveBeenCalledWith(expect.objectContaining({ notebookId: "etym-1", offset: 0 }));
    fireEvent.click(screen.getByRole("button", { name: "Show" }));
    expect(screen.getByRole("button", { name: "Resume" })).toBeInTheDocument();
  });

  it("shows no excluded-roots section when none is excluded", async () => {
    vi.mocked(client.notebookClient.getEtymologyNotebook).mockResolvedValue(mockEtymologyResponse as never);
    renderPage();
    await screen.findByText("graph");
    await waitFor(() => expect(client.quizClient.listExcludedRootFamilies).toHaveBeenCalled());
    expect(screen.queryByText(/Excluded from the Roots quiz/)).not.toBeInTheDocument();
  });
});
