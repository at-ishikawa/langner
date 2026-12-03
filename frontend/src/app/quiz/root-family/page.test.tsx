import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import RootFamilyQuizPage from "./page";
import { quizClient, type RootFamilyRound, type SubmitRootFamilyRoundResponse } from "@/lib/client";
import { useRootFamilyStore } from "@/store/rootFamilyStore";

const mockReplace = vi.fn();
const mockPush = vi.fn();
vi.mock("next/navigation", () => ({ useRouter: () => ({ replace: mockReplace, push: mockPush }) }));

vi.mock("@/lib/client", async () => {
  const actual = await vi.importActual<typeof import("@/lib/client")>("@/lib/client");
  return {
    messageForRpcError: actual.messageForRpcError,
    quizClient: { submitRootFamilyRound: vi.fn() },
  };
});

const key = { notebookId: "nb", origin: "vexanare", language: "Latin", sense: "" };
const round = { families: [key], words: ["vexanate", "vexanthe"], hasNotRelatedGroup: true } as unknown as RootFamilyRound;

function renderPage() {
  return render(
    <ChakraProvider value={defaultSystem}>
      <RootFamilyQuizPage />
    </ChakraProvider>,
  );
}

describe("RootFamilyQuizPage", () => {
  beforeEach(() => {
    mockReplace.mockClear();
    mockPush.mockClear();
    useRootFamilyStore.getState().reset();
  });

  it("goes back to the Roots tab without a session", () => {
    renderPage();
    expect(mockReplace).toHaveBeenCalledWith("/quiz?tab=roots");
  });

  it("plays the rounds in order and ends with a summary", async () => {
    vi.mocked(quizClient.submitRootFamilyRound).mockResolvedValue({ families: [], lookAlikes: [] } as unknown as SubmitRootFamilyRoundResponse);
    useRootFamilyStore.getState().setRounds([round, round]);
    renderPage();
    expect(screen.getByText("Round 1 of 2")).toBeInTheDocument();

    const play = async (last: boolean) => {
      fireEvent.click(screen.getByRole("button", { name: "vexanate" }));
      fireEvent.click(screen.getByRole("group", { name: "Group 1" }));
      fireEvent.click(screen.getByRole("button", { name: "vexanthe" }));
      fireEvent.click(screen.getByRole("group", { name: "Not related" }));
      fireEvent.click(screen.getByRole("button", { name: "Next: name the groups" }));
      fireEvent.click(screen.getByRole("button", { name: "Check answers" }));
      fireEvent.click(await screen.findByRole("button", { name: last ? "Finish" : "Next round" }));
    };
    await play(false);
    expect(screen.getByText("Round 2 of 2")).toBeInTheDocument();
    await play(true);
    expect(screen.getByText("Session complete")).toBeInTheDocument();
  });
});
