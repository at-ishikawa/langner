"use client";

import { Box, Button, Heading, Text } from "@chakra-ui/react";
import { type ResultItem } from "./QuizResultCard";
import type { ResultAction } from "./ResultCardActions";
import { QuizResultsGroupedList } from "./QuizResultsGroupedList";

interface BatchFeedbackProps {
  items: ResultItem[];
  showQuizType?: boolean;
  isFinal: boolean;
  onContinue: () => void;
  onSeeResults: () => void;
  onOverride: ResultAction;
  onUndo: ResultAction;
  onSkip: ResultAction;
  onResume: ResultAction;
}

export function BatchFeedback({
  items,
  showQuizType,
  isFinal,
  onContinue,
  onSeeResults,
  onOverride,
  onUndo,
  onSkip,
  onResume,
}: BatchFeedbackProps) {
  const notSavedCount = items.filter((r) => r.saveError).length;
  const correctCount = items.filter((r) => !r.saveError && r.correct && !r.isSkipped).length;
  const incorrectCount = items.filter((r) => !r.saveError && !r.correct && !r.isSkipped).length;

  return (
    <Box>
      <Heading size="lg" mb={3}>
        Feedback
      </Heading>
      <Box mb={4}>
        <Text fontWeight="bold">Answered: {items.length}</Text>
        <Text color="green.fg" fontWeight="bold">
          Correct: {correctCount}
        </Text>
        <Text color="red.fg" fontWeight="bold">
          Incorrect: {incorrectCount}
        </Text>
        {notSavedCount > 0 && (
          <Text color="orange.fg" fontWeight="bold">
            Not saved: {notSavedCount}
          </Text>
        )}
      </Box>

      <Box pb={20}>
        <QuizResultsGroupedList
          items={items}
          showQuizType={showQuizType}
          onOverride={onOverride}
          onUndo={onUndo}
          onSkip={onSkip}
          onResume={onResume}
        />
      </Box>

      <Box
        position="sticky"
        bottom={0}
        bg="bg"
        borderTopWidth="1px"
        borderTopColor="border"
        mx={-4}
        px={4}
        py={3}
        display="flex"
        flexDirection="column"
        gap={2}
      >
        {/* One clear primary action: keep going, or (on the last batch) go to the
            summary. Stopping early is a quiet, de-emphasized secondary so it
            never competes with "Continue". */}
        <Button w="full" colorPalette="brand" onClick={isFinal ? onSeeResults : onContinue}>
          {isFinal ? "See summary" : "Continue"}
        </Button>
        {!isFinal && (
          <Button w="full" variant="ghost" size="sm" color="fg.muted" onClick={onSeeResults}>
            Finish
          </Button>
        )}
      </Box>
    </Box>
  );
}
