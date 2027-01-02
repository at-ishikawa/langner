"use client";

import { useState } from "react";
import NextLink from "next/link";
import { Box, Button, Input, Text } from "@chakra-ui/react";
import { Card } from "@/components/Card";
import { deleteAccount } from "@/lib/auth";

// DeleteAccount is the Settings control that deletes the signed-in account. It
// first says what goes, then asks for the username before the delete button
// works, so the account can't be deleted by a stray tap. A refusal (a
// published notebook, a wrong username) shows the server's message and code.
export function DeleteAccount({ username, onDeleted }: { username: string; onDeleted: () => void }) {
  const [open, setOpen] = useState(false);
  const [typed, setTyped] = useState("");
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const close = () => {
    setOpen(false);
    setTyped("");
    setError(null);
  };

  const submit = async () => {
    setDeleting(true);
    setError(null);
    try {
      await deleteAccount(typed.trim());
      onDeleted();
    } catch (e) {
      setError(e instanceof Error ? e.message : "Your account wasn't deleted. Try again.");
      setDeleting(false);
    }
  };

  return (
    <Card p={4}>
      <Box display="flex" alignItems="center" justifyContent="space-between" gap={3}>
        <Box minW={0}>
          <Text fontWeight="500" fontSize="sm">
            Delete account
          </Text>
          <Text fontSize="xs" color="fg.muted">
            Permanently delete your account and your data.
          </Text>
        </Box>
        {!open && (
          <Button size="sm" variant="outline" colorPalette="red" flexShrink={0} onClick={() => setOpen(true)}>
            Delete account…
          </Button>
        )}
      </Box>
      {open && (
        <Box mt={4} data-testid="delete-account-confirm">
          <Text fontSize="sm" mb={2}>
            This deletes your learning history and review schedule, your notebooks, the words you saved from
            books, your API keys and your settings, and signs you out everywhere, including the CLI. It
            can&apos;t be undone. Notebooks you published are deleted too, unless other learners study them: hand
            those to a new owner first with <code>langner notebooks transfer</code>, so they don&apos;t lose them.
            See the{" "}
            <NextLink href="/privacy" style={{ textDecoration: "underline" }}>
              privacy policy
            </NextLink>
            .
          </Text>
          <Text fontSize="sm" mb={1}>
            <label htmlFor="delete-account-username">
              Type your username, <strong>{username}</strong>, to confirm:
            </label>
          </Text>
          <Input
            id="delete-account-username"
            size="sm"
            value={typed}
            autoComplete="off"
            onChange={(e) => setTyped(e.target.value)}
          />
          {error && (
            <Box role="alert" bg="red.subtle" color="red.fg" borderRadius="md" px={3} py={2} mt={3} fontSize="sm">
              {error}
            </Box>
          )}
          <Box display="flex" gap={2} mt={3}>
            <Button
              size="sm"
              colorPalette="red"
              flex={1}
              disabled={typed.trim() !== username || deleting}
              loading={deleting}
              onClick={submit}
            >
              Delete my account
            </Button>
            <Button size="sm" variant="outline" flex={1} disabled={deleting} onClick={close}>
              Cancel
            </Button>
          </Box>
        </Box>
      )}
    </Card>
  );
}
