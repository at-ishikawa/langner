"use client";

import { Box, Heading, Text, VStack } from "@chakra-ui/react";
import { QuizResultCard, type ResultItem } from "./QuizResultCard";
import type { ResultAction } from "./ResultCardActions";

interface QuizResultsGroupedListProps {
  items: ResultItem[];
  showQuizType?: boolean;
  onOverride: ResultAction;
  onUndo: ResultAction;
  onSkip: ResultAction;
  onResume: ResultAction;
}

export function QuizResultsGroupedList({
  items,
  showQuizType,
  onOverride,
  onUndo,
  onSkip,
  onResume,
}: QuizResultsGroupedListProps) {
  const notSavedResults = items.filter((r) => r.saveError);
  const saved = items.filter((r) => !r.saveError);
  const correctResults = saved.filter((r) => r.correct && !r.isSkipped);
  const incorrectResults = saved.filter((r) => !r.correct && !r.isSkipped);
  const skippedResults = saved.filter((r) => r.isSkipped);

  return (
    <>
      {notSavedResults.length > 0 && (
        <Box mb={6}>
          <Heading size="md" color="orange.fg" mb={2}>
            Not saved
          </Heading>
          <VStack align="stretch" gap={2}>
            {notSavedResults.map((r) => (
              <QuizResultCard
                key={r.key}
                item={r}
                showQuizType={showQuizType}
                onOverride={onOverride}
                onUndo={onUndo}
                onSkip={onSkip}
                onResume={onResume}
              />
            ))}
          </VStack>
        </Box>
      )}

      {incorrectResults.length > 0 && (
        <Box mb={6}>
          <Heading size="md" color="red.fg" mb={2}>
            Incorrect
          </Heading>
          <VStack align="stretch" gap={2}>
            {incorrectResults.map((r) => (
              <QuizResultCard
                key={r.key}
                item={r}
                showQuizType={showQuizType}
                onOverride={onOverride}
                onUndo={onUndo}
                onSkip={onSkip}
                onResume={onResume}
              />
            ))}
          </VStack>
        </Box>
      )}

      {correctResults.length > 0 && (
        <Box mb={6}>
          <Heading size="md" color="green.fg" mb={2}>
            Correct
          </Heading>
          <VStack align="stretch" gap={2}>
            {correctResults.map((r) => (
              <QuizResultCard
                key={r.key}
                item={r}
                showQuizType={showQuizType}
                onOverride={onOverride}
                onUndo={onUndo}
                onSkip={onSkip}
                onResume={onResume}
              />
            ))}
          </VStack>
        </Box>
      )}

      {skippedResults.length > 0 && (
        <Box mb={6}>
          <Text fontWeight="bold" mb={2} color="fg.muted">
            Excluded from Quizzes ({skippedResults.length})
          </Text>
          <VStack align="stretch" gap={2}>
            {skippedResults.map((r) => (
              <QuizResultCard
                key={r.key}
                item={r}
                showQuizType={showQuizType}
                onOverride={onOverride}
                onUndo={onUndo}
                onSkip={onSkip}
                onResume={onResume}
              />
            ))}
          </VStack>
        </Box>
      )}
    </>
  );
}
