"use client";

import { useCallback, useEffect, useState } from "react";
import { Box, Button, Text, VStack } from "@chakra-ui/react";
import { Card } from "@/components/Card";
import { messageForActionError, notebookClient } from "@/lib/client";
import type { NotebookTransfer } from "@/gen-protos/api/v1/notebook_pb";

// NotebookTransfers is the Settings section for notebook ownership transfers:
// notebooks someone asked the signed-in user to take over (Accept / Decline),
// and the user's own pending requests (Cancel). Owners start a transfer with
// the langner CLI, where they manage their notebooks.
export function NotebookTransfers() {
  const [incoming, setIncoming] = useState<NotebookTransfer[] | null>(null);
  const [outgoing, setOutgoing] = useState<NotebookTransfer[]>([]);
  const [busy, setBusy] = useState<string | null>(null);
  const [message, setMessage] = useState<{ kind: "done" | "error"; text: string } | null>(null);

  // load fetches the pending transfers; failing leaves the lists empty and
  // says so.
  const load = useCallback(
    () =>
      notebookClient
        .listNotebookTransfers({})
        .then((res) => {
          setIncoming(res.incoming);
          setOutgoing(res.outgoing);
        })
        .catch((e) => {
          setIncoming([]);
          setMessage({ kind: "error", text: messageForActionError(e, "Couldn't load your notebook transfers.") });
        }),
    [],
  );

  useEffect(() => {
    void load();
  }, [load]);

  const act = async (key: string, fn: () => Promise<unknown>, done: string, failed: string) => {
    setBusy(key);
    setMessage(null);
    try {
      await fn();
      setMessage({ kind: "done", text: done });
    } catch (e) {
      setMessage({ kind: "error", text: messageForActionError(e, failed) });
    }
    setBusy(null);
    await load();
  };

  if (incoming === null) {
    return <Text fontSize="sm" color="fg.muted">Loading…</Text>;
  }

  return (
    <VStack align="stretch" gap={3}>
      {incoming.length + outgoing.length === 0 && (
        <Text fontSize="sm" color="fg.muted">
          No notebook transfers. When someone asks you to take over a notebook, it shows up here.
        </Text>
      )}
      {incoming.map((t) => (
        <Card key={`in-${t.notebookId}`} p={4} data-testid="incoming-transfer">
          <Text fontWeight="500" fontSize="sm">
            {t.notebookName}
          </Text>
          <Text fontSize="xs" color="fg.muted" mb={3}>
            {t.fromUsername} asked you to take over this notebook. You&apos;ll own it: you can update, publish or
            delete it, and people studying it keep their progress.
          </Text>
          <Box display="flex" gap={2}>
            <Button
              size="sm"
              colorPalette="brand"
              flex={1}
              loading={busy === `accept-${t.notebookId}`}
              disabled={busy !== null}
              onClick={() =>
                act(
                  `accept-${t.notebookId}`,
                  () => notebookClient.respondNotebookTransfer({ notebookId: t.notebookId, accept: true }),
                  `You now own ${t.notebookName}.`,
                  "Couldn't accept this notebook.",
                )
              }
            >
              Accept
            </Button>
            <Button
              size="sm"
              variant="outline"
              flex={1}
              loading={busy === `decline-${t.notebookId}`}
              disabled={busy !== null}
              onClick={() =>
                act(
                  `decline-${t.notebookId}`,
                  () => notebookClient.respondNotebookTransfer({ notebookId: t.notebookId, accept: false }),
                  `Declined ${t.notebookName}.`,
                  "Couldn't decline this notebook.",
                )
              }
            >
              Decline
            </Button>
          </Box>
        </Card>
      ))}
      {outgoing.map((t) => (
        <Card key={`out-${t.notebookId}`} p={4} display="flex" alignItems="center" justifyContent="space-between" gap={3} data-testid="outgoing-transfer">
          <Box minW={0}>
            <Text fontWeight="500" fontSize="sm">
              {t.notebookName}
            </Text>
            <Text fontSize="xs" color="fg.muted">
              Waiting for {t.toUsername} to accept. You own it until they do.
            </Text>
          </Box>
          <Button
            size="sm"
            variant="outline"
            flexShrink={0}
            loading={busy === `cancel-${t.notebookId}`}
            disabled={busy !== null}
            onClick={() =>
              act(
                `cancel-${t.notebookId}`,
                () => notebookClient.cancelNotebookTransfer({ notebookId: t.notebookId }),
                `Withdrew the transfer of ${t.notebookName}.`,
                "Couldn't cancel this transfer.",
              )
            }
          >
            Cancel transfer
          </Button>
        </Card>
      ))}
      {message && (
        <Box
          role={message.kind === "error" ? "alert" : "status"}
          bg={message.kind === "error" ? "red.subtle" : "green.subtle"}
          color={message.kind === "error" ? "red.fg" : "green.fg"}
          borderRadius="md"
          px={3}
          py={2}
          fontSize="sm"
        >
          {message.text}
        </Box>
      )}
    </VStack>
  );
}
