import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor, within } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import RelearnSessionPage from "./page";
import { useRelearnStore } from "@/store/relearnStore";
import type { RelearnRootFamilyRound } from "@/lib/client";

// The Relearn session re-drills a missed root family with the Roots quiz's
// round: sort, name, feedback — graded by SubmitRelearnRootFamilyRound, which
// saves nothing. Invented roots and words only.

const submitRelearnRootFamilyRound = vi.fn();
const submitRootFamilyRound = vi.fn();
const excludeRootFamily = vi.fn();
const overrideRootFamilyMeaning = vi.fn();
const undoRootFamilyOverride = vi.fn();
const retryRelearnRootFamilies = vi.fn();
vi.mock("@/lib/client", async () => {
  const actual = await vi.importActual<typeof import("@/lib/client")>("@/lib/client");
  return {
    QuizType: actual.QuizType,
    messageForRpcError: actual.messageForRpcError,
    messageForActionError: actual.messageForActionError,
    quizClient: {
      submitRelearnRootFamilyRound: (...args: unknown[]) => submitRelearnRootFamilyRound(...args),
      submitRootFamilyRound: (...args: unknown[]) => submitRootFamilyRound(...args),
      excludeRootFamily: (...args: unknown[]) => excludeRootFamily(...args),
      overrideRootFamilyMeaning: (...args: unknown[]) => overrideRootFamilyMeaning(...args),
      undoRootFamilyOverride: (...args: unknown[]) => undoRootFamilyOverride(...args),
      retryRelearnRootFamilies: (...args: unknown[]) => retryRelearnRootFamilies(...args),
    },
  };
});

const pushMock = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: pushMock }) }));

const glorb = { notebookId: "nb", origin: "glorbare", language: "Latin", sense: "" };
const vexan = { notebookId: "nb", origin: "vexanare", language: "Latin", sense: "" };

// glorbare was missed (the target); vexanare is its companion.
const missedRound = {
  round: {
    families: [glorb, vexan],
    words: ["glorbify", "vexanate", "glorpish", "vexantry", "glorbin"],
    hasNotRelatedGroup: true,
  },
  targets: [glorb],
  notebookNames: { nb: "Invented Roots" },
} as unknown as RelearnRootFamilyRound;

// Each word's own definition note, as the Roots feedback shows it; the other
// words have none.
const linkNote = 'Link: shining → making something shine. From L. glorbare, "to shine."';
const memberNotes: Record<string, string> = { glorbify: linkNote };

function response(glorbCorrect: boolean) {
  const family = (key: typeof glorb, meaning: string, correct: boolean, members: [string, string][]) => ({
    key,
    origin: key.origin,
    language: "Latin",
    meaning,
    note: "",
    englishForms: [],
    forms: [],
    sortedCorrectly: correct,
    meaningCorrect: correct,
    correct,
    meaningAnswer: meaning,
    meaningReason: "",
    matchedGroup: 1,
    learnedAt: "",
    nextReviewDate: "",
    members: members.map(([word, m]) => ({
      word,
      meaning: m,
      note: memberNotes[word] ?? "",
      inRound: true,
      placedCorrectly: correct,
      placedGroup: 1,
    })),
  });
  return {
    families: [
      family(glorb, "to shine", glorbCorrect, [
        ["glorbify", "to make something shine"],
        ["glorpish", "slightly shiny"],
      ]),
      family(vexan, "to carry", true, [
        ["vexanate", "to carry from place to place"],
        ["vexantry", "the work of carrying loads"],
      ]),
    ],
    lookAlikes: [{ word: "glorbin", note: "an unrelated word", looksLike: "glorbare", placedCorrectly: true, placedGroup: 0 }],
  };
}

function renderPage() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <RelearnSessionPage />
    </ChakraProvider>,
  );
}

function tapInto(word: string, target: string) {
  fireEvent.click(screen.getByRole("button", { name: word }));
  fireEvent.click(screen.getByRole("group", { name: target }));
}

async function playRound() {
  tapInto("glorbify", "Group 1");
  tapInto("glorpish", "Group 1");
  tapInto("vexanate", "Group 2");
  tapInto("vexantry", "Group 2");
  tapInto("glorbin", "Not related");
  fireEvent.click(screen.getByRole("button", { name: "Next: name the groups" }));
  fireEvent.change(screen.getByLabelText("What does the shared root of Group 1 mean?"), { target: { value: "to shine" } });
  fireEvent.change(screen.getByLabelText("What does the shared root of Group 2 mean?"), { target: { value: "to carry" } });
  fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
  await screen.findByRole("button", { name: "Continue" });
}

describe("Relearn session — root families", () => {
  beforeEach(() => {
    submitRelearnRootFamilyRound.mockReset();
    submitRootFamilyRound.mockReset();
    excludeRootFamily.mockReset();
    overrideRootFamilyMeaning.mockReset();
    undoRootFamilyOverride.mockReset();
    // The server's retry round: with no other missed root to mix in, glorbare
    // keeps its companion.
    retryRelearnRootFamilies.mockReset().mockResolvedValue({ rounds: [missedRound] });
    pushMock.mockReset();
    useRelearnStore.getState().reset();
    useRelearnStore.getState().seedQueue([], [missedRound]);
  });

  it("re-queues a family answered wrong and ends only once it is right, saving nothing", async () => {
    renderPage();
    expect(screen.getByText("1 root family left")).toBeInTheDocument();
    expect(screen.getByText(/Sort these words into 2 groups/)).toBeInTheDocument();
    // Meanings are hidden while sorting.
    expect(screen.queryByText("to make something shine")).not.toBeInTheDocument();
    expect(screen.queryByText(/to shine/)).not.toBeInTheDocument();

    // Pass 1: the missed family is wrong again.
    submitRelearnRootFamilyRound.mockResolvedValueOnce(response(false));
    await playRound();
    expect(submitRelearnRootFamilyRound).toHaveBeenCalledWith({
      families: [glorb, vexan],
      groups: [
        { words: ["glorbify", "glorpish"], meaning: "to shine" },
        { words: ["vexanate", "vexantry"], meaning: "to carry" },
      ],
      notRelated: ["glorbin"],
    });
    expect(submitRootFamilyRound).not.toHaveBeenCalled();
    expect(screen.getByText("to make something shine")).toBeInTheDocument();
    expect(screen.getByText("Comes back later this session.")).toBeInTheDocument();
    expect(screen.getByText("Companion — not counted.")).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: /Exclude/ })).not.toBeInTheDocument();
    expect(screen.queryByText(/Next review/)).not.toBeInTheDocument();

    // The retry round comes from the server; with no other root to mix in it
    // pairs glorbare with the same companion.
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    await waitFor(() => {
      const queue = useRelearnStore.getState().queue;
      expect(queue).toHaveLength(1);
      expect(queue[0].kind === "roots" && queue[0].roots.attempt).toBe(1);
    });
    expect(retryRelearnRootFamilies).toHaveBeenCalledWith({ targets: [glorb], avoid: [glorb, vexan], windowHours: 0 });
    expect(pushMock).not.toHaveBeenCalled();

    // Pass 2: the re-queued round, fresh, answered right.
    expect(await screen.findByText(/Sort these words into 2 groups/)).toBeInTheDocument();
    submitRelearnRootFamilyRound.mockResolvedValueOnce(response(true));
    await playRound();
    expect(screen.getByText("Relearned — cleared for this session.")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    expect(useRelearnStore.getState().queue).toHaveLength(0);
    expect(useRelearnStore.getState().clearedFamilies).toBe(1);
    expect(useRelearnStore.getState().totalAnswers).toBe(2);
    await waitFor(() => expect(pushMock).toHaveBeenCalledWith("/quiz/relearn/complete"));
    expect(excludeRootFamily).not.toHaveBeenCalled();
  });

  it("shows each word's own note in the feedback only, not while sorting", async () => {
    renderPage();
    expect(screen.queryByText(linkNote)).not.toBeInTheDocument();
    submitRelearnRootFamilyRound.mockResolvedValueOnce(response(false));
    await playRound();
    const word = screen.getByText("to make something shine").parentElement!;
    expect(within(word).getByText(linkNote)).toBeInTheDocument();
    expect(screen.getAllByTestId("root-family-member-note")).toHaveLength(1);
    const other = screen.getByText("slightly shiny").parentElement!;
    expect(within(other).queryByTestId("root-family-member-note")).not.toBeInTheDocument();
  });

  it("names the notebook of a companion borrowed from another notebook", async () => {
    // vexanare now comes from another notebook the learner has played.
    const borrowed = { ...vexan, notebookId: "other-nb" };
    const round = {
      ...missedRound,
      round: { ...missedRound.round, families: [glorb, borrowed] },
      notebookNames: { nb: "Invented Roots", "other-nb": "Invented Verbs" },
    } as unknown as RelearnRootFamilyRound;
    useRelearnStore.getState().reset();
    useRelearnStore.getState().seedQueue([], [round]);
    const res = response(true);
    res.families[1].key = borrowed;
    submitRelearnRootFamilyRound.mockResolvedValueOnce(res);
    renderPage();
    await playRound();
    expect(screen.getByText("Companion from Invented Verbs — not counted.")).toBeInTheDocument();
    expect(screen.getByText("Relearned — cleared for this session.")).toBeInTheDocument();
    expect(screen.queryByText("Companion — not counted.")).not.toBeInTheDocument();
  });

  it("a failed check shows the coded error and keeps the round", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    submitRelearnRootFamilyRound.mockRejectedValueOnce(
      new ConnectError("Couldn't check this round. This Relearn session has expired — start Relearn again. (Error RLN-103)", Code.NotFound),
    );
    renderPage();
    tapInto("glorbify", "Group 1");
    tapInto("glorpish", "Group 1");
    tapInto("vexanate", "Group 2");
    tapInto("vexantry", "Group 2");
    tapInto("glorbin", "Not related");
    fireEvent.click(screen.getByRole("button", { name: "Next: name the groups" }));
    fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("(Error RLN-103)");
    expect(useRelearnStore.getState().queue).toHaveLength(1);
    expect(useRelearnStore.getState().totalAnswers).toBe(0);
  });

  describe("Mark as correct / incorrect — local only", () => {
    const targetCard = () =>
      within(screen.getAllByTestId("root-family-feedback").find((c) => c.textContent?.includes("glorbare")) as HTMLElement);

    it("marking a wrong meaning correct (sort right) clears the family; no RPC, nothing saved", async () => {
      const res = response(false);
      res.families[0].sortedCorrectly = true; // only the meaning was wrong
      submitRelearnRootFamilyRound.mockResolvedValueOnce(res);
      renderPage();
      await playRound();
      expect(targetCard().getByText("Comes back later this session.")).toBeInTheDocument();
      expect(targetCard().queryByRole("button", { name: /Exclude/ })).not.toBeInTheDocument();
      // A companion is not counted, so it has no mark button.
      const companion = within(screen.getAllByTestId("root-family-feedback").find((c) => c.textContent?.includes("vexanare")) as HTMLElement);
      expect(companion.queryByRole("button", { name: /Mark as/ })).not.toBeInTheDocument();

      fireEvent.click(targetCard().getByRole("button", { name: "Mark as correct" }));
      expect(targetCard().getByText("✓ Meaning")).toBeInTheDocument();
      expect(targetCard().getByText("✓ Correct")).toBeInTheDocument();
      expect(targetCard().getByText("Relearned — cleared for this session.")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Continue" }));

      expect(useRelearnStore.getState().queue).toHaveLength(0);
      expect(useRelearnStore.getState().clearedFamilies).toBe(1);
      expect(overrideRootFamilyMeaning).not.toHaveBeenCalled();
      expect(undoRootFamilyOverride).not.toHaveBeenCalled();
      expect(submitRootFamilyRound).not.toHaveBeenCalled();
    });

    it("a correct meaning on a wrong sort still comes back", async () => {
      submitRelearnRootFamilyRound.mockResolvedValueOnce(response(false)); // sort and meaning wrong
      renderPage();
      await playRound();
      fireEvent.click(targetCard().getByRole("button", { name: "Mark as correct" }));
      expect(targetCard().getByText("✗ Incorrect — sorting")).toBeInTheDocument();
      expect(targetCard().getByText("Comes back later this session.")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Continue" }));
      await waitFor(() => expect(useRelearnStore.getState().queue[0]?.kind).toBe("roots"));
      expect(useRelearnStore.getState().queue).toHaveLength(1);
      expect(retryRelearnRootFamilies).toHaveBeenCalledWith(expect.objectContaining({ targets: [glorb] }));
      expect(overrideRootFamilyMeaning).not.toHaveBeenCalled();
    });

    it("marking a right meaning incorrect re-queues it; Undo puts it back", async () => {
      submitRelearnRootFamilyRound.mockResolvedValueOnce(response(true));
      renderPage();
      await playRound();
      fireEvent.click(targetCard().getByRole("button", { name: "Mark as incorrect" }));
      expect(targetCard().getByText("Comes back later this session.")).toBeInTheDocument();
      fireEvent.click(targetCard().getByRole("button", { name: "Undo" }));
      expect(targetCard().getByText("Relearned — cleared for this session.")).toBeInTheDocument();
      fireEvent.click(targetCard().getByRole("button", { name: "Mark as incorrect" }));
      fireEvent.click(screen.getByRole("button", { name: "Continue" }));
      await waitFor(() => expect(useRelearnStore.getState().queue[0]?.kind).toBe("roots"));
      const queue = useRelearnStore.getState().queue;
      expect(queue).toHaveLength(1);
      expect(queue[0].kind === "roots" && queue[0].roots.targets).toEqual([glorb]);
      expect(useRelearnStore.getState().clearedFamilies).toBe(0);
      expect(overrideRootFamilyMeaning).not.toHaveBeenCalled();
      expect(undoRootFamilyOverride).not.toHaveBeenCalled();
    });
  });
});
