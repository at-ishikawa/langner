"use client";

import { useState } from "react";
import { Box, Button, Text } from "@chakra-ui/react";
import { messageForActionError } from "@/lib/client";
import type { ResultItem } from "@/components/QuizResultCard";

export type ResultAction = (item: ResultItem) => Promise<void>;

interface ResultCardActionsProps {
  item: ResultItem;
  onOverride: ResultAction;
  onUndo: ResultAction;
  onSkip: ResultAction;
  onResume: ResultAction;
}

// ResultCardActions is the footer of a quiz result card (vocabulary and
// grammar): Mark as correct/incorrect, Undo, Exclude/Resume. Each action is a
// server call; the card only changes once the server confirms it (the store
// update happens after the RPC resolves). While a call is in flight every
// button is disabled, and when it fails the error is shown right here on the
// card it concerns and the card stays as it was — never a silent no-op.
export function ResultCardActions({ item, onOverride, onUndo, onSkip, onResume }: ResultCardActionsProps) {
  const [pending, setPending] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const run = async (action: ResultAction) => {
    setPending(true);
    setError(null);
    try {
      await action(item);
    } catch (err) {
      setError(messageForActionError(err, "Couldn't save this change. Please try again."));
    } finally {
      setPending(false);
    }
  };

  return (
    <Box>
      <Box display="flex" flexWrap="wrap" gap={2} alignItems="center">
        {!item.isOverridden && !item.isSkipped && item.noteId && item.attemptId && (
          <Button
            size="sm"
            variant="outline"
            colorPalette={item.correct ? "red" : "brand"}
            disabled={pending}
            onClick={() => run(onOverride)}
          >
            {item.correct ? "Mark as incorrect" : "Mark as correct"}
          </Button>
        )}

        {item.isOverridden && item.noteId && item.attemptId && (
          <Button size="sm" variant="ghost" colorPalette="brand" disabled={pending} onClick={() => run(onUndo)}>
            Undo override
          </Button>
        )}

        {item.isSkipped
          ? item.noteId && (
              <Button size="sm" variant="outline" colorPalette="brand" disabled={pending} onClick={() => run(onResume)}>
                Resume
              </Button>
            )
          : !item.isOverridden && item.noteId && (
              <Button size="sm" variant="outline" colorPalette="gray" disabled={pending} onClick={() => run(onSkip)}>
                Exclude
              </Button>
            )}
      </Box>
      {error && (
        <Text role="alert" color="red.fg" fontSize="sm" mt={2}>
          {error}
        </Text>
      )}
    </Box>
  );
}
