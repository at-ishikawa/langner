import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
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
  QuizType: { QUIZ_TYPE_UNSPECIFIED: 0, STANDARD: 1, REVERSE: 2, FREEFORM: 3, ETYMOLOGY_ORIGIN: 4, RELEARN: 7, GRAMMAR: 8, SENTENCE: 9 },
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

const windowInput = () => screen.getByRole("spinbutton", { name: /Look back over the last/ });

const card = (entry: string): RelearnCard => ({ entry, noteId: BigInt(1) }) as RelearnCard;

describe("RelearnStart", () => {
  beforeEach(() => {
    window.localStorage.clear();
    startRelearnQuiz.mockReset();
    pushMock.mockReset();
    useRelearnStore.getState().reset();
  });

  it("loads the pool with the 12-hour default and shows the word count", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a"), card("b")] });
    renderStart();
    expect(await screen.findByText("2 words to relearn")).toBeInTheDocument();
    expect(startRelearnQuiz).toHaveBeenCalledTimes(1);
    expect(startRelearnQuiz).toHaveBeenCalledWith({ windowHours: 12 });
    expect(windowInput()).toHaveValue(12);
  });

  it("shows the empty state when nothing is pooled, with the quiz types still to pick", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [] });
    const user = userEvent.setup();
    renderStart();
    expect(await screen.findByText("Nothing to relearn.")).toBeInTheDocument();
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
    const roots = screen.getByRole("checkbox", { name: /^Roots/ });
    expect(roots).toBeChecked();
    await user.click(roots);
    expect(roots).not.toBeChecked();
  });

  it("a quick-pick chip fills the input and reloads with it", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a")] });
    renderStart();
    await screen.findByText("1 word to relearn");
    fireEvent.click(screen.getByRole("button", { name: "168h" }));
    expect(windowInput()).toHaveValue(168);
    await waitFor(() => expect(startRelearnQuiz).toHaveBeenLastCalledWith({ windowHours: 168 }));
    expect(screen.getByRole("button", { name: "168h" })).toHaveAttribute("aria-pressed", "true");
  });

  it("typing a valid value reloads once, on blur or Enter — not per keystroke", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a")] });
    renderStart();
    await screen.findByText("1 word to relearn");
    startRelearnQuiz.mockClear();
    fireEvent.change(windowInput(), { target: { value: "3" } });
    fireEvent.change(windowInput(), { target: { value: "36" } });
    expect(startRelearnQuiz).not.toHaveBeenCalled();
    fireEvent.keyDown(windowInput(), { key: "Enter" });
    fireEvent.blur(windowInput());
    await waitFor(() => expect(startRelearnQuiz).toHaveBeenCalledWith({ windowHours: 36 }));
    expect(startRelearnQuiz).toHaveBeenCalledTimes(1);
  });

  it.each(["", "0", "1.5", "721", "-3"])("an invalid value (%j) shows an inline message and calls nothing", async (value) => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a")] });
    renderStart();
    await screen.findByText("1 word to relearn");
    startRelearnQuiz.mockClear();
    fireEvent.change(windowInput(), { target: { value } });
    fireEvent.blur(windowInput());
    expect(await screen.findByText("Enter a whole number of hours from 1 to 720.")).toBeInTheDocument();
    expect(windowInput()).toHaveAttribute("aria-invalid", "true");
    expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
    expect(startRelearnQuiz).not.toHaveBeenCalled();
  });

  it("remembers the last window and restores it", async () => {
    startRelearnQuiz.mockResolvedValue({ cards: [card("a")] });
    const { unmount } = renderStart();
    await screen.findByText("1 word to relearn");
    fireEvent.click(screen.getByRole("button", { name: "48h" }));
    await waitFor(() => expect(startRelearnQuiz).toHaveBeenLastCalledWith({ windowHours: 48 }));
    expect(window.localStorage.getItem("langner.relearnWindowHours")).toBe("48");
    unmount();

    startRelearnQuiz.mockClear();
    renderStart();
    await waitFor(() => expect(startRelearnQuiz).toHaveBeenCalledWith({ windowHours: 48 }));
    expect(startRelearnQuiz).toHaveBeenCalledTimes(1);
    expect(windowInput()).toHaveValue(48);
  });

  it("works without storage, on the default", async () => {
    const getItem = vi.spyOn(Storage.prototype, "getItem").mockImplementation(() => {
      throw new Error("storage disabled");
    });
    const setItem = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
      throw new Error("storage disabled");
    });
    try {
      startRelearnQuiz.mockResolvedValue({ cards: [card("a")] });
      renderStart();
      await waitFor(() => expect(startRelearnQuiz).toHaveBeenCalledWith({ windowHours: 12 }));
      fireEvent.click(screen.getByRole("button", { name: "24h" }));
      await waitFor(() => expect(startRelearnQuiz).toHaveBeenLastCalledWith({ windowHours: 24 }));
    } finally {
      getItem.mockRestore();
      setItem.mockRestore();
    }
  });

  it("shows the server's coded message when it rejects the window", async () => {
    const { ConnectError, Code } = await import("@connectrpc/connect");
    startRelearnQuiz.mockRejectedValue(
      new ConnectError("Choose a look-back between 1 and 720 hours. (Error RLN-104)", Code.InvalidArgument),
    );
    renderStart();
    expect(await screen.findByRole("alert")).toHaveTextContent("Choose a look-back between 1 and 720 hours. (Error RLN-104)");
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

  it("counts missed root families and seeds their rounds mixed with the words", async () => {
    const glorb = { notebookId: "nb", origin: "glorbare", language: "Latin", sense: "" };
    const rootRound = { round: { families: [glorb], words: ["glorbify", "glorbin"], hasNotRelatedGroup: true }, targets: [glorb] };
    startRelearnQuiz.mockResolvedValue({ cards: [card("a")], rootFamilyRounds: [rootRound], undrillableRootFamilies: 1 });
    renderStart();
    expect(await screen.findByText("1 word and 1 root family to relearn")).toBeInTheDocument();
    expect(screen.getByRole("status")).toHaveTextContent("1 missed root family can't be re-drilled here");
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    expect(useRelearnStore.getState().queue.map((it) => it.kind).sort()).toEqual(["card", "roots"]);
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

  describe("quiz types", () => {
    const glorb = { notebookId: "nb", origin: "glorbare", language: "Latin", sense: "" };
    const typed = (entry: string, sourceQuizType: number): RelearnCard =>
      ({ entry, noteId: BigInt(entry.length), sourceQuizType }) as RelearnCard;
    const pool = {
      cards: [typed("break the ice", 1), typed("lose one's temper", 2), typed("under the weather", 2), typed("a post", 8)],
      rootFamilyRounds: [{ round: { families: [glorb], words: ["glorbify"], hasNotRelatedGroup: true }, targets: [glorb] }],
    };
    const box = (name: RegExp) => screen.getByRole("checkbox", { name });

    it("counts and starts Word → Sentence misses as their own quiz type", async () => {
      startRelearnQuiz.mockResolvedValue({ cards: [typed("break the ice", 1), typed("call it a day", 9), typed("hit the road", 9)] });
      const user = userEvent.setup();
      renderStart();
      expect(await screen.findByText("3 words to relearn")).toBeInTheDocument();
      expect(box(/^Word → Sentence/)).toBeChecked();
      expect(box(/^Word → Sentence/).closest("label")).toHaveTextContent("(2 words)");
      await user.click(box(/^Word → Meaning/));
      expect(screen.getByText("2 words to relearn")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Start" }));
      const queue = useRelearnStore.getState().queue;
      expect(queue.map((item) => (item.kind === "card" ? item.card.entry : item.kind)).sort()).toEqual(["call it a day", "hit the road"]);
    });

    it("ticks every quiz type by default and counts each", async () => {
      startRelearnQuiz.mockResolvedValue(pool);
      renderStart();
      expect(await screen.findByText("4 words and 1 root family to relearn")).toBeInTheDocument();
      for (const [name, count] of [[/^Word → Meaning/, "(1 word)"], [/^Meaning → Word/, "(2 words)"], [/^Grammar/, "(1 word)"], [/^Roots/, "(1 root family)"]] as const) {
        expect(box(name)).toBeChecked();
        expect(box(name).closest("label")).toHaveTextContent(count);
      }
    });

    it("starts only the ticked quiz types, and remembers the choice", async () => {
      startRelearnQuiz.mockResolvedValue(pool);
      const user = userEvent.setup();
      const { unmount } = renderStart();
      await screen.findByText("4 words and 1 root family to relearn");
      await user.click(box(/^Word → Meaning/));
      await user.click(box(/^Grammar/));
      await user.click(box(/^Roots/));
      expect(screen.getByText("2 words to relearn")).toBeInTheDocument();
      fireEvent.click(screen.getByRole("button", { name: "Start" }));
      const queue = useRelearnStore.getState().queue;
      expect(queue.map((it) => (it.kind === "card" ? it.card.entry : it.kind)).sort()).toEqual(["lose one's temper", "under the weather"]);

      unmount();
      renderStart();
      await screen.findByText("2 words to relearn");
      expect(box(/^Meaning → Word/)).toBeChecked();
      expect(box(/^Word → Meaning/)).not.toBeChecked();
      expect(box(/^Roots/)).not.toBeChecked();
    });

    it("can't start with nothing ticked or nothing in the ticked types", async () => {
      startRelearnQuiz.mockResolvedValue({ cards: [typed("break the ice", 1)] });
      const user = userEvent.setup();
      renderStart();
      await screen.findByText("1 word to relearn");
      await user.click(box(/^Word → Meaning/));
      expect(screen.getByText("Nothing to relearn in the ticked quiz types.")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
      for (const name of [/^Meaning → Word/, /^Word → Sentence/, /^Grammar/, /^Roots/]) await user.click(box(name));
      expect(screen.getByText("Pick at least one quiz type.")).toBeInTheDocument();
      expect(screen.getByRole("button", { name: "Start" })).toBeDisabled();
    });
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
