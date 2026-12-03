import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import RelearnSessionPage from "./page";
import { useRelearnStore } from "@/store/relearnStore";
import { quizClient, type RelearnRootFamilyRound } from "@/lib/client";

vi.mock("@/lib/client", async (orig) => {
  const actual = await orig<typeof import("@/lib/client")>();
  return {
    ...actual,
    quizClient: { submitRelearnRootFamilyRound: vi.fn(), retryRelearnRootFamilies: vi.fn() },
  };
});
const pushMock = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: pushMock }) }));

// Invented roots and words only. A Relearn round of three families: glorbare
// is the missed one (the target); vexanare and plimtor are companions.
const key = (origin: string) => ({ notebookId: "nb", origin, language: "Latin", sense: "" });
const glorb = key("glorbare");
const vexan = key("vexanare");
const plimt = key("plimtor");
const skarv = key("skarvus");
const wordsOf: Record<string, string[]> = {
  glorbare: ["glorbify", "glorpish"],
  vexanare: ["vexanate", "vexantry"],
  plimtor: ["plimtic", "plimtomania"],
  skarvus: ["skarvid", "unskarvable"],
};
const roundOf = (families: ReturnType<typeof key>[], targets: ReturnType<typeof key>[]) =>
  ({
    round: { families, words: families.flatMap((k) => wordsOf[k.origin]), hasNotRelatedGroup: false },
    targets,
    notebookNames: { nb: "Invented Roots" },
  }) as unknown as RelearnRootFamilyRound;

// The graded round: glorbare named wrong, the companions right.
const graded = {
  families: [glorb, vexan, plimt].map((k) => ({
    key: k,
    origin: k.origin,
    language: "Latin",
    meaning: "",
    englishForms: [],
    forms: [],
    sortedCorrectly: true,
    meaningCorrect: k !== glorb,
    correct: k !== glorb,
    matchedGroup: 1,
    members: wordsOf[k.origin].map((word) => ({ word, meaning: "", inRound: true, placedCorrectly: true, placedGroup: 1, parts: [] })),
    attemptId: BigInt(0),
    counted: false,
  })),
  lookAlikes: [],
};

function renderPage() {
  render(
    <ChakraProvider value={defaultSystem}>
      <RelearnSessionPage />
    </ChakraProvider>,
  );
}

// answerRound sorts every word into its family's group, names them and
// checks — the grade itself comes from the mocked server.
async function answerRound() {
  const groups = [glorb, vexan, plimt];
  groups.forEach((k, g) => {
    for (const w of wordsOf[k.origin]) {
      fireEvent.click(screen.getByRole("button", { name: w }));
      fireEvent.click(screen.getByRole("group", { name: `Group ${g + 1}` }));
    }
  });
  fireEvent.click(screen.getByRole("button", { name: "Next: name the groups" }));
  fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
  await screen.findAllByTestId("root-family-feedback");
}

describe("Relearn root-family retry", () => {
  beforeEach(() => {
    vi.mocked(quizClient.submitRelearnRootFamilyRound).mockReset().mockResolvedValue(graded as never);
    vi.mocked(quizClient.retryRelearnRootFamilies).mockReset();
    useRelearnStore.getState().reset();
    useRelearnStore.getState().seedQueue([], [roundOf([glorb, vexan, plimt], [glorb])], 24);
  });

  it("retries a wrong root in a fresh round with other roots than the ones just sorted", async () => {
    vi.mocked(quizClient.retryRelearnRootFamilies).mockResolvedValue({ rounds: [roundOf([glorb, skarv], [glorb])] } as never);
    renderPage();
    await answerRound();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    await waitFor(() => expect(quizClient.retryRelearnRootFamilies).toHaveBeenCalledTimes(1));
    expect(quizClient.retryRelearnRootFamilies).toHaveBeenCalledWith({
      targets: [glorb],
      avoid: [glorb, vexan, plimt],
      windowHours: 24,
    });
    // The fresh round: glorbare mixed with skarvus, not the companions just sorted.
    expect(await screen.findByRole("button", { name: "skarvid" })).toBeInTheDocument();
    expect(screen.queryByRole("button", { name: "vexanate" })).not.toBeInTheDocument();
    expect(screen.getByRole("button", { name: "glorbify" })).toBeInTheDocument();
  });

  it("shows a failed retry with its code and keeps the root until Try again succeeds", async () => {
    vi.mocked(quizClient.retryRelearnRootFamilies)
      .mockRejectedValueOnce(new ConnectError("Couldn't set up the retry of this round. (Error RLN-105)", Code.FailedPrecondition))
      .mockResolvedValueOnce({ rounds: [roundOf([glorb, skarv], [glorb])] } as never);
    renderPage();
    await answerRound();
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));

    expect(await screen.findByRole("alert")).toHaveTextContent("RLN-105");
    expect(useRelearnStore.getState().queue).toHaveLength(1);
    fireEvent.click(screen.getByRole("button", { name: "Try again" }));
    expect(await screen.findByRole("button", { name: "skarvid" })).toBeInTheDocument();
    expect(screen.queryByRole("alert")).not.toBeInTheDocument();
  });
});
