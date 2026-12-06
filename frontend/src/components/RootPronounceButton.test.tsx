import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import { RootPronounceButton, isSpokenPart } from "./RootPronounceButton";
import { quizClient } from "@/lib/client";

vi.mock("@/lib/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/client")>()),
  quizClient: { getPronunciation: vi.fn() },
}));

// FakeAudio stands in for HTMLAudioElement: play() records the source and
// fires "playing" (or rejects when failPlay is set).
class FakeAudio {
  static played: string[] = [];
  static failPlay = false;
  onplaying: (() => void) | null = null;
  onended: (() => void) | null = null;
  constructor(public src: string) {}
  play() {
    if (FakeAudio.failPlay) return Promise.reject(new Error("NotSupportedError"));
    FakeAudio.played.push(this.src);
    this.onplaying?.();
    return Promise.resolve();
  }
}

let blobs: Blob[] = [];

beforeEach(() => {
  vi.mocked(quizClient.getPronunciation).mockReset();
  FakeAudio.played = [];
  FakeAudio.failPlay = false;
  blobs = [];
  vi.stubGlobal("Audio", FakeAudio);
  URL.createObjectURL = vi.fn((b: Blob) => {
    blobs.push(b);
    return `blob:${blobs.length}`;
  });
});

function renderButton(text: string, language = "Latin") {
  return render(
    <ChakraProvider value={defaultSystem}>
      <RootPronounceButton text={text} language={language} />
    </ChakraProvider>,
  );
}

const wav = { audio: new Uint8Array([82, 73, 70, 70]), mimeType: "audio/wav" };

describe("RootPronounceButton", () => {
  it("fetches the root's audio in its language and plays it", async () => {
    vi.mocked(quizClient.getPronunciation).mockResolvedValueOnce(wav as never);
    renderButton("facere");

    const button = screen.getByRole("button", { name: "Play Latin pronunciation of facere" });
    fireEvent.click(button);

    await waitFor(() => expect(button).toHaveAttribute("data-state", "playing"));
    expect(quizClient.getPronunciation).toHaveBeenCalledWith({ language: "Latin", text: "facere" });
    expect(FakeAudio.played).toEqual(["blob:1"]);
    expect(blobs[0].type).toBe("audio/wav");
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("shows a spinner and disables the button while the audio is generated", async () => {
    let resolve: (v: typeof wav) => void = () => {};
    vi.mocked(quizClient.getPronunciation).mockReturnValueOnce(new Promise((r) => (resolve = r)) as never);
    renderButton("scribere");

    const button = screen.getByRole("button", { name: "Play Latin pronunciation of scribere" });
    fireEvent.click(button);

    await waitFor(() => expect(button).toHaveAttribute("data-state", "loading"));
    expect(button).toBeDisabled();
    expect(button.textContent).not.toContain("🔊");
    resolve(wav);
    await waitFor(() => expect(button).toHaveAttribute("data-state", "playing"));
    expect(button).not.toBeDisabled();
  });

  it("plays a second tap from the session cache without another request", async () => {
    vi.mocked(quizClient.getPronunciation).mockResolvedValue(wav as never);
    const { unmount } = renderButton("logos", "Greek");
    const button = screen.getByRole("button", { name: "Play Greek pronunciation of logos" });
    fireEvent.click(button);
    await waitFor(() => expect(FakeAudio.played).toHaveLength(1));
    unmount();

    // Another surface showing the same root (language spelled differently).
    renderButton("logos", "greek");
    fireEvent.click(screen.getByRole("button", { name: "Play greek pronunciation of logos" }));
    await waitFor(() => expect(FakeAudio.played).toHaveLength(2));

    expect(quizClient.getPronunciation).toHaveBeenCalledTimes(1);
    expect(FakeAudio.played).toEqual(["blob:1", "blob:1"]);
  });

  it("shows the server's coded message when the audio can't be generated", async () => {
    vi.mocked(quizClient.getPronunciation).mockRejectedValueOnce(
      new ConnectError(
        "Couldn't play this pronunciation. It hasn't been generated yet — add an API key in Settings to generate it. (Error PRN-101)",
        Code.FailedPrecondition,
      ),
    );
    renderButton("ducere");
    const button = screen.getByRole("button", { name: "Play Latin pronunciation of ducere" });
    fireEvent.click(button);

    expect(await screen.findByRole("alert")).toHaveTextContent(
      "Couldn't play this pronunciation. It hasn't been generated yet — add an API key in Settings to generate it. (Error PRN-101)",
    );
    expect(button).toHaveAttribute("data-state", "error");
    expect(FakeAudio.played).toEqual([]);
  });

  it("says so when the request fails without a code", async () => {
    vi.mocked(quizClient.getPronunciation).mockRejectedValueOnce(new TypeError("Failed to fetch"));
    renderButton("agere");
    fireEvent.click(screen.getByRole("button", { name: "Play Latin pronunciation of agere" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't play this pronunciation. Check your connection and try again.");
  });

  it("shows PRN-107 when the browser can't play the audio", async () => {
    vi.mocked(quizClient.getPronunciation).mockResolvedValueOnce(wav as never);
    FakeAudio.failPlay = true;
    renderButton("capere");
    fireEvent.click(screen.getByRole("button", { name: "Play Latin pronunciation of capere" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("(Error PRN-107)");
  });

  it("does not open the card or link it sits in", async () => {
    vi.mocked(quizClient.getPronunciation).mockResolvedValueOnce(wav as never);
    const onCardClick = vi.fn();
    render(
      <ChakraProvider value={defaultSystem}>
        <div onClick={onCardClick}>
          <RootPronounceButton text="mittere" language="Latin" />
        </div>
      </ChakraProvider>,
    );
    fireEvent.click(screen.getByRole("button", { name: "Play Latin pronunciation of mittere" }));
    await waitFor(() => expect(FakeAudio.played).toHaveLength(1));
    expect(onCardClick).not.toHaveBeenCalled();
  });
});

describe("isSpokenPart", () => {
  it("speaks roots and untyped parts, not prefixes or suffixes", () => {
    expect(isSpokenPart("root")).toBe(true);
    expect(isSpokenPart(undefined)).toBe(true);
    expect(isSpokenPart("")).toBe(true);
    expect(isSpokenPart("Prefix")).toBe(false);
    expect(isSpokenPart("suffix")).toBe(false);
  });
});
