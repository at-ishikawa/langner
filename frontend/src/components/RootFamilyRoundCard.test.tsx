import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import RootFamilyRoundCard from "./RootFamilyRoundCard";
import { quizClient, type RootFamilyRound, type SubmitRootFamilyRoundResponse } from "@/lib/client";

vi.mock("@/lib/client", async () => {
  const actual = await vi.importActual<typeof import("@/lib/client")>("@/lib/client");
  return {
    messageForRpcError: actual.messageForRpcError,
    messageForActionError: actual.messageForActionError,
    quizClient: {
      submitRootFamilyRound: vi.fn(),
      excludeRootFamily: vi.fn(),
      resumeRootFamily: vi.fn(),
      overrideRootFamilyMeaning: vi.fn(),
      undoRootFamilyOverride: vi.fn(),
    },
  };
});

// Invented roots and words only.
const glorb = { notebookId: "nb", origin: "glorbare", language: "Latin", sense: "" };
const vexan = { notebookId: "nb", origin: "vexanare", language: "Latin", sense: "" };

const round = {
  families: [glorb, vexan],
  targets: [glorb, vexan],
  words: ["glorbify", "vexanate", "glorpish", "vexantry", "glorbin"],
  hasNotRelatedGroup: true,
} as unknown as RootFamilyRound;

const linkNote = 'Link: shining → making something shine. From L. glorbare, "to shine."';

const response = {
  families: [
    {
      key: glorb,
      origin: "glorbare",
      language: "Latin",
      meaning: "to shine",
      note: "Look for glorb or glorp.",
      englishForms: ["glorb", "glorp"],
      forms: ["glorbatum"],
      sortedCorrectly: false,
      meaningCorrect: true,
      correct: false,
      meaningAnswer: "to shine",
      meaningReason: "",
      matchedGroup: 1,
      learnedAt: "2026-06-10",
      counted: true,
      nextReviewDate: "",
      members: [
        { word: "glorbescent", meaning: "beginning to shine", inRound: false, placedCorrectly: false, placedGroup: 0 },
        {
          word: "glorbify", meaning: "to make something shine", inRound: true, placedCorrectly: true, placedGroup: 1,
          note: linkNote,
          parts: [
            { origin: "glorbare", type: "root", language: "Latin", meaning: "to shine" },
            { origin: "-ify", type: "suffix", language: "Latin", meaning: "to make" },
          ],
        },
        { word: "glorpish", meaning: "slightly shiny", inRound: true, placedCorrectly: false, placedGroup: 2 },
      ],
    },
    {
      key: vexan,
      origin: "vexanare",
      language: "Latin",
      meaning: "to carry",
      note: "",
      englishForms: ["vexan"],
      forms: [],
      sortedCorrectly: false,
      meaningCorrect: false,
      correct: false,
      meaningAnswer: "to throw",
      meaningReason: "Expected answer: \"to carry\".",
      matchedGroup: 2,
      learnedAt: "2026-06-10",
      counted: true,
      nextReviewDate: "",
      members: [
        { word: "vexanate", meaning: "to carry from place to place", inRound: true, placedCorrectly: true, placedGroup: 2 },
        { word: "vexantry", meaning: "the work of carrying loads", inRound: true, placedCorrectly: true, placedGroup: 2 },
      ],
    },
  ],
  lookAlikes: [
    { word: "glorbin", note: "from an unrelated word for a small cup", looksLike: "glorbare", placedCorrectly: true, placedGroup: 0 },
  ],
} as unknown as SubmitRootFamilyRoundResponse;

function renderCard(onNext = vi.fn()) {
  render(
    <ChakraProvider value={defaultSystem}>
      <RootFamilyRoundCard round={round} nextLabel="Next round" onNext={onNext} />
    </ChakraProvider>,
  );
  return onNext;
}

const group = (name: string) => screen.getByRole("group", { name });

function tapInto(word: string, target: string) {
  fireEvent.click(screen.getByRole("button", { name: word }));
  fireEvent.click(group(target));
}

function sortAll() {
  tapInto("glorbify", "Group 1");
  tapInto("glorpish", "Group 1");
  tapInto("vexanate", "Group 2");
  tapInto("vexantry", "Group 2");
  tapInto("glorbin", "Not related");
}

function nameGroups(first = "to shine", second = "to carry") {
  fireEvent.click(screen.getByRole("button", { name: "Next: name the groups" }));
  fireEvent.change(screen.getByLabelText("What does the shared root of Group 1 mean?"), { target: { value: first } });
  fireEvent.change(screen.getByLabelText("What does the shared root of Group 2 mean?"), { target: { value: second } });
}

describe("RootFamilyRoundCard", () => {
  beforeEach(() => {
    vi.mocked(quizClient.submitRootFamilyRound).mockReset();
    vi.mocked(quizClient.excludeRootFamily).mockReset();
    vi.mocked(quizClient.resumeRootFamily).mockReset();
    vi.mocked(quizClient.overrideRootFamilyMeaning).mockReset();
    vi.mocked(quizClient.undoRootFamilyOverride).mockReset();
  });

  it("sorts by tapping a word and then a group, and words can be moved again", () => {
    renderCard();
    expect(screen.getByText(/Sort these words into 2 groups/)).toBeInTheDocument();
    const next = screen.getByRole("button", { name: "Next: name the groups" });
    expect(next).toBeDisabled();

    tapInto("glorbify", "Group 2");
    expect(within(group("Group 2")).getByRole("button", { name: "glorbify" })).toBeInTheDocument();
    tapInto("glorbify", "Group 1");
    expect(within(group("Group 1")).getByRole("button", { name: "glorbify" })).toBeInTheDocument();
    expect(within(group("Group 2")).queryByRole("button", { name: "glorbify" })).not.toBeInTheDocument();

    tapInto("glorpish", "Group 1");
    tapInto("vexanate", "Group 2");
    tapInto("vexantry", "Group 2");
    expect(next).toBeDisabled();
    tapInto("glorbin", "Not related");
    expect(next).toBeEnabled();
  });

  it("sorts by drag and drop", () => {
    renderCard();
    const word = screen.getByRole("button", { name: "vexanate" });
    fireEvent.dragStart(word);
    fireEvent.dragOver(group("Group 2"));
    fireEvent.drop(group("Group 2"));
    expect(within(group("Group 2")).getByRole("button", { name: "vexanate" })).toBeInTheDocument();
    expect(within(group("Words to sort")).queryByRole("button", { name: "vexanate" })).not.toBeInTheDocument();
  });

  it("hides meanings until the feedback, then shows every word of each family", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    renderCard();
    sortAll();
    expect(screen.queryByText("to make something shine")).not.toBeInTheDocument();
    nameGroups();
    expect(screen.queryByText("to make something shine")).not.toBeInTheDocument();
    expect(screen.queryByText(/“to shine”/)).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    await screen.findByText("to make something shine");

    expect(quizClient.submitRootFamilyRound).toHaveBeenCalledWith({
      families: [glorb, vexan],
      targets: [glorb, vexan],
      groups: [
        { words: ["glorbify", "glorpish"], meaning: "to shine" },
        { words: ["vexanate", "vexantry"], meaning: "to carry" },
      ],
      notRelated: ["glorbin"],
    });
    const cards = screen.getAllByTestId("root-family-feedback");
    expect(cards).toHaveLength(2);
    // The full family, including a word that was not in this round.
    expect(within(cards[0]).getByText("glorbescent")).toBeInTheDocument();
    expect(within(cards[0]).getByText("(not in this round)")).toBeInTheDocument();
    expect(within(cards[0]).getByText("beginning to shine")).toBeInTheDocument();
    // A misplaced word says where it was put and where it belongs.
    expect(within(cards[0]).getByText("You put it in Group 2; it belongs to glorbare.")).toBeInTheDocument();
    expect(within(cards[1]).getByText(/You wrote: “to throw”/)).toBeInTheDocument();
    expect(screen.getByText("from an unrelated word for a small cup")).toBeInTheDocument();
  });

  it("lists where a root's meaning and its words' root parts came from behind a Sources control, only in the feedback", async () => {
    const alpha = { sourceId: "alpha", name: "Alpha Dictionary", license: "CC BY-SA 4.0", link: "https://alpha.example.org/wiki/glorbare" };
    const sourced = structuredClone(response) as unknown as SubmitRootFamilyRoundResponse;
    sourced.families[0].fieldSources = { meaning: alpha } as never;
    sourced.families[0].members[1].parts[0].fieldSources = { meaning: alpha } as never;
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(sourced);
    renderCard();
    sortAll();
    nameGroups();
    expect(screen.queryByTestId("feedback-sources")).not.toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    const [glorbCard, vexanCard] = await screen.findAllByTestId("root-family-feedback");
    // No inline attribution; one collapsed Sources control on the sourced card.
    expect(within(glorbCard).queryByText(/Alpha Dictionary/)).not.toBeInTheDocument();
    const control = within(glorbCard).getByRole("button", { name: /Sources/ });
    expect(control).toHaveAttribute("aria-expanded", "false");
    fireEvent.click(control);
    const list = within(glorbCard).getByTestId("feedback-sources-list");
    expect(within(list).getAllByRole("listitem").map((li) => li.textContent)).toEqual([
      "Root glorbare — Alpha Dictionary ↗",
      "Licenses: see the notebook ›",
    ]);
    expect(list).not.toHaveTextContent("CC BY");
    expect(within(list).getByRole("link", { name: "Alpha Dictionary ↗" })).toHaveAttribute("href", alpha.link);
    expect(within(list).getByRole("link", { name: "Licenses: see the notebook ›" }).getAttribute("href")).toMatch(/^\/notebooks\/etymology\/.+\?origin=glorbare$/);
    // A card with nothing sourced has no control.
    expect(within(vexanCard).queryByTestId("feedback-sources")).not.toBeInTheDocument();
  });

  it("puts Check answers on the left of Back to sorting", () => {
    renderCard();
    sortAll();
    nameGroups();
    const names = screen.getAllByRole("button").map((b) => b.textContent);
    expect(names.indexOf("Check answers")).toBeGreaterThanOrEqual(0);
    expect(names.indexOf("Check answers")).toBeLessThan(names.indexOf("Back to sorting"));
  });

  it("going back to sorting after naming sends and shows the changed sort", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    renderCard();
    sortAll();
    nameGroups();
    fireEvent.click(screen.getByRole("button", { name: "Back to sorting" }));
    tapInto("glorpish", "Group 2");
    fireEvent.click(screen.getByRole("button", { name: "Next: name the groups" }));
    // The naming step shows the new groups, keeping the typed meanings.
    expect(screen.getByText("glorbify")).toBeInTheDocument();
    expect(screen.getByText("vexanate, glorpish, vexantry")).toBeInTheDocument();
    expect(screen.getByLabelText("What does the shared root of Group 1 mean?")).toHaveValue("to shine");

    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    await screen.findByText("to make something shine");
    expect(quizClient.submitRootFamilyRound).toHaveBeenCalledWith(
      expect.objectContaining({
        groups: [
          { words: ["glorbify"], meaning: "to shine" },
          { words: ["vexanate", "glorpish", "vexantry"], meaning: "to carry" },
        ],
      }),
    );
  });

  it("breaks each word of a family down into all its origin parts", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    renderCard();
    sortAll();
    nameGroups();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    const word = (await screen.findByText("to make something shine")).parentElement!;
    for (const text of ["glorbare", "(to shine)", "-ify", "(to make)", "suffix", "+"]) {
      expect(within(word).getByText(text)).toBeInTheDocument();
    }
    // A word without parts shows no breakdown.
    const other = screen.getByText("slightly shiny").parentElement!;
    expect(within(other).queryByText("+")).not.toBeInTheDocument();
  });

  it("shows each word's own note, as written, under its breakdown only in the feedback", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    renderCard();
    sortAll();
    nameGroups();
    expect(screen.queryByText(linkNote)).not.toBeInTheDocument();
    expect(screen.queryByTestId("root-family-member-note")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));

    const word = (await screen.findByText("to make something shine")).parentElement!;
    // The full text, Link: prefix included, after the meaning and breakdown.
    const note = within(word).getByText(linkNote);
    expect(note).toHaveAttribute("data-testid", "root-family-member-note");
    expect(within(word).getByText("-ify").compareDocumentPosition(note) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(screen.getAllByTestId("root-family-member-note")).toHaveLength(1);
    // A word without a note shows only its meaning, as before.
    const other = screen.getByText("slightly shiny").parentElement!;
    expect(within(other).queryByTestId("root-family-member-note")).not.toBeInTheDocument();
    // The breakdown's root 🔊 is still there beside the note.
    expect(within(word).getByRole("button", { name: "Play Latin pronunciation of glorbare" })).toBeInTheDocument();
  });

  // quiz-ui-invariants U4: a root's 🔊 appears once the roots are revealed
  // (the feedback), never while sorting or naming, where no root is shown.
  it("offers each root's pronunciation only in the feedback, on the root and its words' root parts", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    renderCard();
    expect(screen.queryByTestId("root-pronounce")).not.toBeInTheDocument();
    sortAll();
    nameGroups();
    expect(screen.queryByTestId("root-pronounce")).not.toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));

    const glorbCard = (await screen.findAllByTestId("root-family-feedback"))[0];
    // The family header and glorbify's breakdown both name the root.
    expect(within(glorbCard).getAllByRole("button", { name: "Play Latin pronunciation of glorbare" })).toHaveLength(2);
    expect(within(glorbCard).queryByRole("button", { name: /pronunciation of -ify/ })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Play Latin pronunciation of vexanare" })).toBeInTheDocument();
  });

  it("shows the error code of a failed submit and stays on the round", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockRejectedValue(
      new ConnectError("Couldn't save this round. (Error RFQ-101)", Code.Internal),
    );
    renderCard();
    sortAll();
    nameGroups();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't save this round. (Error RFQ-101)");
    expect(screen.queryAllByTestId("root-family-feedback")).toHaveLength(0);
    expect(screen.getByRole("button", { name: "Check answers" })).toBeEnabled();
    expect(screen.getByLabelText("What does the shared root of Group 1 mean?")).toHaveValue("to shine");
  });

  it("shows a plain message, not an uncoded failure's internals, or the key message for a key problem", async () => {
    vi.mocked(quizClient.submitRootFamilyRound)
      .mockRejectedValueOnce(new ConnectError("dial tcp 10.0.0.1:8080: connection refused", Code.Unavailable))
      .mockRejectedValueOnce(new ConnectError("no LLM API key", Code.FailedPrecondition));
    renderCard();
    sortAll();
    nameGroups();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't save this round.");
    expect(screen.getByRole("alert")).not.toHaveTextContent("dial tcp");

    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    await waitFor(() => expect(screen.getByRole("alert")).toHaveTextContent("Add one in Settings"));
    expect(screen.queryAllByTestId("root-family-feedback")).toHaveLength(0);
  });

  it("disables the buttons while the round is being checked", async () => {
    let resolve: (r: SubmitRootFamilyRoundResponse) => void = () => {};
    vi.mocked(quizClient.submitRootFamilyRound).mockReturnValue(
      new Promise<SubmitRootFamilyRoundResponse>((r) => {
        resolve = r;
      }),
    );
    renderCard();
    sortAll();
    nameGroups();
    const check = screen.getByRole("button", { name: "Check answers" });
    fireEvent.click(check);
    fireEvent.click(check);

    expect(check).toBeDisabled();
    expect(screen.getByRole("button", { name: "Back to sorting" })).toBeDisabled();
    expect(screen.getByLabelText("What does the shared root of Group 1 mean?")).toBeDisabled();
    expect(quizClient.submitRootFamilyRound).toHaveBeenCalledTimes(1);

    resolve(response);
    await screen.findByText("to make something shine");
  });

  it("excludes a family only after the server confirms, and shows a failure's code", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    vi.mocked(quizClient.excludeRootFamily)
      .mockRejectedValueOnce(new ConnectError("Couldn't exclude this root family. (Error RFQ-111)", Code.Internal))
      .mockResolvedValueOnce({} as never);
    renderCard();
    sortAll();
    nameGroups();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    const card = within((await screen.findAllByTestId("root-family-feedback"))[0]);

    fireEvent.click(card.getByRole("button", { name: "Exclude from quiz" }));
    expect(await card.findByRole("alert")).toHaveTextContent("(Error RFQ-111)");
    expect(card.getByRole("button", { name: "Exclude from quiz" })).toBeInTheDocument();

    fireEvent.click(card.getByRole("button", { name: "Exclude from quiz" }));
    await card.findByRole("button", { name: "Resume" });
    expect(quizClient.excludeRootFamily).toHaveBeenLastCalledWith({ key: glorb });
    expect(card.getByText(/Excluded/)).toBeInTheDocument();
  });

  it("never shows an uncoded failure's internals on Exclude", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    vi.mocked(quizClient.excludeRootFamily).mockRejectedValue(
      new ConnectError("dial tcp 10.0.0.1:5432: connection refused", Code.Unavailable),
    );
    renderCard();
    sortAll();
    nameGroups();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    const card = within((await screen.findAllByTestId("root-family-feedback"))[0]);

    fireEvent.click(card.getByRole("button", { name: "Exclude from quiz" }));
    expect(await card.findByRole("alert")).toHaveTextContent("Couldn't exclude this root family.");
    expect(card.getByRole("alert")).not.toHaveTextContent("dial tcp");
    expect(card.getByRole("button", { name: "Exclude from quiz" })).toBeInTheDocument();
  });

  it("moves on only from the feedback", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(response);
    const onNext = renderCard();
    sortAll();
    nameGroups();
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    fireEvent.click(await screen.findByRole("button", { name: "Next round" }));
    await waitFor(() => expect(onNext).toHaveBeenCalledTimes(1));
  });

  describe("Mark as correct / incorrect (meaning only)", () => {
    // glorbare: sorted ✗, meaning ✓ (attempt 6); vexanare: sorted ✓,
    // meaning ✗ (attempt 7).
    const saved = {
      ...response,
      families: [
        { ...response.families[0], attemptId: BigInt(6) },
        { ...response.families[1], sortedCorrectly: true, attemptId: BigInt(7), nextReviewDate: "" },
      ],
    } as unknown as SubmitRootFamilyRoundResponse;
    const original = { meaningCorrect: false, status: "misunderstood", quality: 1, intervalDays: 1 };

    async function feedbackCards() {
      vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue(saved);
      renderCard();
      sortAll();
      nameGroups();
      fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
      const cards = await screen.findAllByTestId("root-family-feedback");
      return { glorbCard: within(cards[0]), vexanCard: within(cards[1]) };
    }

    it("flips only the meaning, after the server confirms, and Undo restores it", async () => {
      const { vexanCard } = await feedbackCards();
      expect(vexanCard.getByText("✗ Meaning")).toBeInTheDocument();
      expect(vexanCard.getByText("✗ Incorrect — meaning")).toBeInTheDocument();

      let confirm: (v: unknown) => void = () => {};
      vi.mocked(quizClient.overrideRootFamilyMeaning).mockReturnValue(new Promise((r) => (confirm = r)) as never);
      fireEvent.click(vexanCard.getByRole("button", { name: "Mark as correct" }));
      expect(quizClient.overrideRootFamilyMeaning).toHaveBeenCalledWith({ attemptId: BigInt(7), markCorrect: true });
      // In flight: disabled, and nothing flipped yet.
      expect(vexanCard.getByText("✗ Meaning")).toBeInTheDocument();
      expect(vexanCard.queryByRole("button", { name: "Mark as correct" })).not.toBeInTheDocument();
      expect(vexanCard.getAllByRole("button").filter((b) => (b as HTMLButtonElement).disabled)).toHaveLength(1);

      confirm({ sortedCorrectly: true, meaningCorrect: true, correct: true, nextReviewDate: "2026-06-13", original });
      expect(await vexanCard.findByText("✓ Meaning")).toBeInTheDocument();
      expect(vexanCard.getByText("✓ Sorted")).toBeInTheDocument();
      expect(vexanCard.getByText("✓ Correct")).toBeInTheDocument();
      expect(vexanCard.getByText("Next review: 2026-06-13")).toBeInTheDocument();

      vi.mocked(quizClient.undoRootFamilyOverride).mockResolvedValue({ sortedCorrectly: true, meaningCorrect: false, correct: false, nextReviewDate: "" } as never);
      fireEvent.click(vexanCard.getByRole("button", { name: "Undo" }));
      expect(await vexanCard.findByText("✗ Meaning")).toBeInTheDocument();
      expect(quizClient.undoRootFamilyOverride).toHaveBeenCalledWith({ attemptId: BigInt(7), original });
      expect(vexanCard.getByRole("button", { name: "Mark as correct" })).toBeInTheDocument();
    });

    it("a correct meaning on a wrong sort stays wrong overall, because of the sorting", async () => {
      const { glorbCard } = await feedbackCards();
      expect(glorbCard.getByText("✗ Incorrect — sorting")).toBeInTheDocument();
      vi.mocked(quizClient.overrideRootFamilyMeaning).mockResolvedValue({ sortedCorrectly: false, meaningCorrect: false, correct: false, nextReviewDate: "", original } as never);
      fireEvent.click(glorbCard.getByRole("button", { name: "Mark as incorrect" }));
      expect(await glorbCard.findByText("✗ Meaning")).toBeInTheDocument();
      expect(glorbCard.getByText("✗ Sorted")).toBeInTheDocument();
      expect(glorbCard.getByText("✗ Incorrect — sorting and meaning")).toBeInTheDocument();
    });

    it("a coded error leaves the card unchanged and shows the code", async () => {
      const { vexanCard } = await feedbackCards();
      vi.mocked(quizClient.overrideRootFamilyMeaning).mockRejectedValue(
        new ConnectError("Couldn't change this answer. (Error RFQ-115)", Code.FailedPrecondition),
      );
      fireEvent.click(vexanCard.getByRole("button", { name: "Mark as correct" }));
      expect(await vexanCard.findByRole("alert")).toHaveTextContent("(Error RFQ-115)");
      expect(vexanCard.getByText("✗ Meaning")).toBeInTheDocument();
      expect(vexanCard.getByRole("button", { name: "Mark as correct" })).toBeEnabled();
    });
  });
});
