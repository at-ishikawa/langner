import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import RootFamilyStart from "./RootFamilyStart";
import { quizClient } from "@/lib/client";
import { useRootFamilyStore } from "@/store/rootFamilyStore";

const mockPush = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ push: mockPush }) }));

vi.mock("@/lib/client", async () => {
  const actual = await vi.importActual<typeof import("@/lib/client")>("@/lib/client");
  return {
    messageForRpcError: actual.messageForRpcError,
    messageForActionError: actual.messageForActionError,
    quizClient: {
      getRootFamilyOptions: vi.fn(),
      startRootFamilyQuiz: vi.fn(),
      resumeRootFamily: vi.fn(),
    },
  };
});

const plimtKey = { notebookId: "roots", origin: "plimtor", language: "Greek", sense: "" };

function renderStart() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <RootFamilyStart />
    </ChakraProvider>,
  );
}

describe("RootFamilyStart", () => {
  beforeEach(() => {
    mockPush.mockClear();
    useRootFamilyStore.getState().reset();
    vi.mocked(quizClient.getRootFamilyOptions).mockResolvedValue({
      notebooks: [{ notebookId: "roots", name: "Invented Roots", familyCount: 4, dueFamilyCount: 3 }],
      excludedFamilies: [{ key: plimtKey, notebookName: "Invented Roots", meaning: "to fear", englishForms: ["plimt"] }],
    } as never);
    vi.mocked(quizClient.startRootFamilyQuiz).mockReset();
    vi.mocked(quizClient.resumeRootFamily).mockReset();
  });

  it("starts the picked notebooks and opens the quiz", async () => {
    const rounds = [{ families: [plimtKey], words: ["plimtic", "plimtomania", "plimtish"], hasNotRelatedGroup: true }];
    vi.mocked(quizClient.startRootFamilyQuiz).mockResolvedValue({ rounds } as never);
    renderStart();
    await userEvent.click(await screen.findByRole("checkbox", { name: /Invented Roots/ }));
    expect(screen.getByText("3 root families due")).toBeInTheDocument();
    fireEvent.click(screen.getByRole("button", { name: "Start" }));

    await waitFor(() => expect(mockPush).toHaveBeenCalledWith("/quiz/root-family"));
    expect(quizClient.startRootFamilyQuiz).toHaveBeenCalledWith({ notebookIds: ["roots"] });
    expect(useRootFamilyStore.getState().rounds).toEqual(rounds);
  });

  it("shows a coded error when the quiz can't start, and stays", async () => {
    vi.mocked(quizClient.startRootFamilyQuiz).mockRejectedValue(
      new ConnectError(
        "Couldn't start the root family quiz. A look-alike word in your etymology notebook is also a member of its root family; remove it from look_alikes. (Error RFQ-107)",
        Code.Internal,
      ),
    );
    renderStart();
    await userEvent.click(await screen.findByRole("checkbox", { name: /Invented Roots/ }));
    fireEvent.click(screen.getByRole("button", { name: "Start" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("(Error RFQ-107)");
    expect(mockPush).not.toHaveBeenCalled();
  });

  it("resumes an excluded family only once the server confirmed", async () => {
    vi.mocked(quizClient.resumeRootFamily)
      .mockRejectedValueOnce(new ConnectError("Couldn't resume this root family. (Error RFQ-110)", Code.NotFound))
      .mockResolvedValueOnce({} as never);
    renderStart();
    const resume = await screen.findByRole("button", { name: "Resume" });

    fireEvent.click(resume);
    expect(await screen.findByRole("alert")).toHaveTextContent("(Error RFQ-110)");
    expect(screen.getByText("plimtor")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(screen.queryByText("plimtor")).not.toBeInTheDocument());
    expect(quizClient.resumeRootFamily).toHaveBeenLastCalledWith({ key: plimtKey });
  });

  it("shows only the coded error when the options can't load, not the no-roots message", async () => {
    vi.mocked(quizClient.getRootFamilyOptions).mockRejectedValue(
      new ConnectError("Couldn't load the root families. (Error RFQ-106)", Code.Internal),
    );
    renderStart();
    expect(await screen.findByRole("alert")).toHaveTextContent("Couldn't load the root families. (Error RFQ-106)");
    expect(screen.queryByText(/No etymology notebook has a root/)).toBeNull();
  });
});
