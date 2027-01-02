import { describe, it, expect, vi, beforeEach } from "vitest";
import { render, screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";
import { ChakraProvider, defaultSystem } from "@chakra-ui/react";
import { ConnectError, Code } from "@connectrpc/connect";
import { NotebookTransfers } from "./NotebookTransfers";

const { notebookClient } = vi.hoisted(() => ({
  notebookClient: {
    listNotebookTransfers: vi.fn(),
    respondNotebookTransfer: vi.fn(),
    cancelNotebookTransfer: vi.fn(),
  },
}));
vi.mock("@/lib/client", async (importOriginal) => ({
  ...(await importOriginal<typeof import("@/lib/client")>()),
  notebookClient,
}));

const incoming = {
  notebookId: "nb_idioms",
  notebookName: "Everyday Idioms",
  fromUsername: "user_alice",
  toUsername: "user_test",
  createdAt: "2027-01-02T00:00:00Z",
};
const outgoing = { ...incoming, notebookId: "nb_roots", notebookName: "Latin Roots", fromUsername: "user_test", toUsername: "user_bob" };

function renderIt() {
  render(
    <ChakraProvider value={defaultSystem}>
      <NotebookTransfers />
    </ChakraProvider>,
  );
}

describe("NotebookTransfers", () => {
  beforeEach(() => {
    vi.clearAllMocks();
  });

  it("lists requests received with Accept first, and requests sent with Cancel transfer", async () => {
    notebookClient.listNotebookTransfers.mockResolvedValue({ incoming: [incoming], outgoing: [outgoing] });
    renderIt();

    const card = await screen.findByTestId("incoming-transfer");
    expect(card).toHaveTextContent("Everyday Idioms");
    expect(card).toHaveTextContent("user_alice asked you to take over this notebook.");
    const buttons = within(card).getAllByRole("button").map((b) => b.textContent);
    expect(buttons).toEqual(["Accept", "Decline"]);
    const sent = screen.getByTestId("outgoing-transfer");
    expect(sent).toHaveTextContent("Waiting for user_bob to accept.");
    expect(within(sent).getByRole("button", { name: "Cancel transfer" })).toBeInTheDocument();
  });

  it("accepts a request and reloads the list", async () => {
    notebookClient.listNotebookTransfers
      .mockResolvedValueOnce({ incoming: [incoming], outgoing: [] })
      .mockResolvedValueOnce({ incoming: [], outgoing: [] });
    notebookClient.respondNotebookTransfer.mockResolvedValue({ notebookId: "nb_idioms", accepted: true });
    const user = userEvent.setup();
    renderIt();

    await user.click(await screen.findByRole("button", { name: "Accept" }));

    expect(notebookClient.respondNotebookTransfer).toHaveBeenCalledWith({ notebookId: "nb_idioms", accept: true });
    expect(await screen.findByRole("status")).toHaveTextContent("You now own Everyday Idioms.");
    expect(screen.getByText(/No notebook transfers\./)).toBeInTheDocument();
  });

  it("declines and cancels through their own RPCs", async () => {
    notebookClient.listNotebookTransfers.mockResolvedValue({ incoming: [incoming], outgoing: [outgoing] });
    notebookClient.respondNotebookTransfer.mockResolvedValue({});
    notebookClient.cancelNotebookTransfer.mockResolvedValue({});
    const user = userEvent.setup();
    renderIt();

    await user.click(await screen.findByRole("button", { name: "Decline" }));
    expect(notebookClient.respondNotebookTransfer).toHaveBeenCalledWith({ notebookId: "nb_idioms", accept: false });
    await user.click(await screen.findByRole("button", { name: "Cancel transfer" }));
    expect(notebookClient.cancelNotebookTransfer).toHaveBeenCalledWith({ notebookId: "nb_roots" });
  });

  it("shows a failed action's message with its code", async () => {
    const failure = "Couldn't accept this notebook. Its owner changed since it was sent. (Error NBT-108)";
    notebookClient.listNotebookTransfers.mockResolvedValue({ incoming: [incoming], outgoing: [] });
    notebookClient.respondNotebookTransfer.mockImplementation(async () => {
      throw new ConnectError(failure, Code.FailedPrecondition);
    });
    const user = userEvent.setup();
    renderIt();

    await user.click(await screen.findByRole("button", { name: "Accept" }));

    expect(await screen.findByRole("alert")).toHaveTextContent(failure);
  });
});
