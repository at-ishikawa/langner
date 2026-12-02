import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import RelearnStart from "./RelearnStart";
import { useRelearnStore } from "@/store/relearnStore";
import type { RelearnCard } from "@/lib/client";

const startRelearnQuiz = vi.fn();
vi.mock("@/lib/client", async () => ({
  messageForActionError: (await vi.importActual<typeof import("@/lib/client")>("@/lib/client")).messageForActionError,
  quizClient: {
    startRelearnQuiz: (...args: unknown[]) => startRelearnQuiz(...args),
  },
  QuizType: { QUIZ_TYPE_UNSPECIFIED: 0, STANDARD: 1, REVERSE: 2, FREEFORM: 3, ETYMOLOGY_ORIGIN: 4, RELEARN: 7, GRAMMAR: 8 },
}));

const pushMock = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: pushMock }) }));

function renderStart() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <RelearnStart />
    </ChakraProvider>,
  );
}

const card = (entry: string): RelearnCard => ({ entry, noteId: BigInt(1) }) as RelearnCard;

describe("RelearnStart", () => {
  beforeEach(() => {
    startRelearnQuiz.mockReset();
    pushMock.mockReset();
    useRelearnStore.getState().reset();
  });

  it("loads the pool and shows the word count", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a"), card("b")] });
    renderStart();
    expect(await screen.findByText("2 words to relearn")).toBeInTheDocument();
    expect(startRelearnQuiz).toHaveBeenCalledWith({ windowHours: 24 });
  });

  it("shows the empty state when nothing is pooled", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [] });
    renderStart();
    expect(await screen.findByText("Nothing to relearn.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
  });

  it("reloads with a different window when a preset is chosen", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a")] });
    renderStart();
    await screen.findByText("1 word to relearn");
    fireEvent.click(screen.getByText(/6 hours/));
    await waitFor(() => expect(startRelearnQuiz).toHaveBeenLastCalledWith({ windowHours: 6 }));
  });

  it("seeds the queue and navigates on Start", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a"), card("b")] });
    renderStart();
    await screen.findByText("2 words to relearn");
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    expect(
      useRelearnStore.getState().queue.map((it) => (it.kind === "card" ? it.card.entry : undefined)),
    ).toEqual(["a", "b"]);
    expect(pushMock).toHaveBeenCalledWith("/quiz/relearn/session");
  });

  it("counts missed root families and seeds their rounds after the words", async () => {
    const glorb = { notebookId: "nb", origin: "glorbare", language: "Latin", sense: "" };
    const rootRound = { round: { families: [glorb], words: ["glorbify", "glorbin"], hasNotRelatedGroup: true }, targets: [glorb] };
    startRelearnQuiz.mockResolvedValue({ cards: [card("a")], rootFamilyRounds: [rootRound], undrillableRootFamilies: 1 });
    renderStart();
    expect(await screen.findByText("1 word and 1 root family to relearn")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("1 missed root family can't be re-drilled here");
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    expect(useRelearnStore.getState().queue.map((it) => it.kind)).toEqual(["card", "roots"]);
  });

  it("starts with only root families to relearn", async () => {
    const glorb = { notebookId: "nb", origin: "glorbare", language: "Latin", sense: "" };
    startRelearnQuiz.mockResolvedValue({
      cards: [],
      rootFamilyRounds: [{ round: { families: [glorb], words: ["glorbify"], hasNotRelatedGroup: true }, targets: [glorb] }],
    });
    renderStart();
    expect(await screen.findByText("1 root family to relearn")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start" })).toBeEnabled();
  });

  it("shows the coded message when loading fails with one", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    startRelearnQuiz.mockRejectedValue(new ConnectError("Couldn't load what to relearn. (Error RFQ-106)", Code.Internal));
    renderStart();
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load what to relearn. (Error RFQ-106)");
  });

  it("shows an error when loading fails", async () => {
    startRelearnQuiz.mockRejectedValue(new Error("boom"));
    renderStart();
    expect(await screen.findByRole("alert")).toHaveTextContent("Failed to load");
  });
});
