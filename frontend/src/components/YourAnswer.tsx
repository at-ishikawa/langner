"use client";

import { Box, Text } from "@chakra-ui/react";

export type AnswerStatus = "correct" | "incorrect" | "excluded" | "notSaved";

const STATUS_STYLES: Record<AnswerStatus, { bg: string; color: string; glyph: string; label: string }> = {
  correct: { bg: "green.subtle", color: "green.fg", glyph: "✓", label: "Correct" },
  incorrect: { bg: "red.subtle", color: "red.fg", glyph: "✗", label: "Incorrect" },
  excluded: { bg: "gray.subtle", color: "gray.fg", glyph: "—", label: "Excluded" },
  notSaved: { bg: "orange.subtle", color: "orange.fg", glyph: "!", label: "Not saved" },
};

export function StatusChip({ status }: { status: AnswerStatus }) {
  const styles = STATUS_STYLES[status];
  return (
    <Box
      bg={styles.bg}
      color={styles.color}
      px={2}
      py={0.5}
      borderRadius="full"
      display="inline-flex"
      alignItems="center"
      gap={1}
      flexShrink={0}
    >
      <Text as="span" fontSize="xs" fontWeight="bold">
        {styles.glyph}
      </Text>
      <Text as="span" fontSize="xs" fontWeight="medium">
        {styles.label}
      </Text>
    </Box>
  );
}

// YourAnswer is the last line of every vocabulary feedback — after the
// expected answer and the other side of the card — in both quiz directions:
// what the learner typed. The
// correct / incorrect mark of that answer is not repeated here; every feedback
// box shows it first, at its top (StatusChip, or FeedbackActions' banner). An
// empty answer (Don't know) shows "(no answer)".
export function YourAnswer({
  answer,
  overridden = false,
}: {
  answer: string;
  overridden?: boolean;
}) {
  return (
    <Box display="flex" alignItems="center" gap={2} data-testid="result-your-answer">
      <Text fontSize="sm" color="fg.muted" minW={0} css={{ overflowWrap: "anywhere" }}>
        <Text as="span" fontSize="xs">your answer · </Text>
        <Text as="span" color="fg">
          {answer.trim() ? <>&ldquo;{answer}&rdquo;</> : "(no answer)"}
        </Text>
        {overridden && (
          <Text as="span" fontSize="xs" fontStyle="italic">
            {" "}(overridden)
          </Text>
        )}
      </Text>
    </Box>
  );
}
