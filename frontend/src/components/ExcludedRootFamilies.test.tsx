import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, fireEvent, waitFor } from "@testing-library/react";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import ExcludedRootFamilies from "./ExcludedRootFamilies";
import { quizClient, type RootFamilySummary } from "@/lib/client";

vi.mock("@/lib/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/client")>()),
  quizClient: { resumeRootFamily: vi.fn() },
}));

const plimtKey = { notebookId: "roots", origin: "plimtor", language: "Greek", sense: "" };
const excluded = [
  { key: plimtKey, notebookName: "Invented Roots", meaning: "to fear", englishForms: ["plimt"] },
] as unknown as RootFamilySummary[];

describe("ExcludedRootFamilies", () => {
  beforeEach(() => vi.mocked(quizClient.resumeRootFamily).mockReset());

  it("resumes an excluded family only once the server confirmed", async () => {
    vi.mocked(quizClient.resumeRootFamily)
      .mockRejectedValueOnce(new ConnectError("Couldn't resume this root family. (Error RFQ-110)", Code.NotFound))
      .mockResolvedValueOnce({} as never);
    render(<ChakraProvider value={defaultSystem}><ExcludedRootFamilies families={excluded} /></ChakraProvider>);

    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    expect(await screen.findByRole("alert")).toHaveTextContent("(Error RFQ-110)");
    expect(screen.getByText("plimtor")).toBeInTheDocument();

    fireEvent.click(screen.getByRole("button", { name: "Resume" }));
    await waitFor(() => expect(screen.queryByText("plimtor")).not.toBeInTheDocument());
    expect(quizClient.resumeRootFamily).toHaveBeenLastCalledWith({ key: plimtKey });
  });

  it("offers each excluded root's pronunciation in its language", () => {
    render(<ChakraProvider value={defaultSystem}><ExcludedRootFamilies families={excluded} /></ChakraProvider>);
    expect(screen.getByRole("button", { name: "Play Greek pronunciation of plimtor" })).toBeInTheDocument();
  });

  it("renders nothing when no family is excluded", () => {
    const { container } = render(<ChakraProvider value={defaultSystem}><ExcludedRootFamilies families={[]} /></ChakraProvider>);
    expect(container.textContent).toBe("");
  });
});
