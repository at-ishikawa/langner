"use client";

import { Box, Heading, Text, VStack } from "@chakra-ui/react";
import type { GrammarResultState } from "@/store/grammarStore";
import type { ResultAction } from "@/components/ResultCardActions";
import { GrammarFeedbackCard } from "@/components/GrammarFeedbackCard";

// Grammar version of QuizResultsGroupedList: same Not saved / Incorrect /
// Correct / Excluded grouping and headings, but renders the labelled+diffed
// GrammarFeedbackCard.
interface GrammarResultsGroupedListProps {
  results: GrammarResultState[]; // paired with their global index for actions
  onOverride: ResultAction;
  onUndo: ResultAction;
  onSkip: ResultAction;
  onResume: ResultAction;
}

export function GrammarResultsGroupedList({
  results,
  onOverride,
  onUndo,
  onSkip,
  onResume,
}: GrammarResultsGroupedListProps) {
  const withIndex = results.map((result, index) => ({ result, index }));
  const notSaved = withIndex.filter((r) => r.result.saveError);
  const saved = withIndex.filter((r) => !r.result.saveError);
  const incorrect = saved.filter((r) => !r.result.correct && !r.result.isSkipped);
  const correct = saved.filter((r) => r.result.correct && !r.result.isSkipped);
  const skipped = saved.filter((r) => r.result.isSkipped);

  const render = ({ result, index }: { result: GrammarResultState; index: number }) => (
    <GrammarFeedbackCard
      key={result.noteId.toString()}
      result={result}
      index={index}
      onOverride={onOverride}
      onUndo={onUndo}
      onSkip={onSkip}
      onResume={onResume}
    />
  );

  return (
    <>
      {notSaved.length > 0 && (
        <Box mb={6}>
          <Heading size="md" color="orange.fg" mb={2}>
            Not saved
          </Heading>
          <VStack align="stretch" gap={2}>
            {notSaved.map(render)}
          </VStack>
        </Box>
      )}

      {incorrect.length > 0 && (
        <Box mb={6}>
          <Heading size="md" color="red.fg" mb={2}>
            Incorrect
          </Heading>
          <VStack align="stretch" gap={2}>
            {incorrect.map(render)}
          </VStack>
        </Box>
      )}

      {correct.length > 0 && (
        <Box mb={6}>
          <Heading size="md" color="green.fg" mb={2}>
            Correct
          </Heading>
          <VStack align="stretch" gap={2}>
            {correct.map(render)}
          </VStack>
        </Box>
      )}

      {skipped.length > 0 && (
        <Box mb={6}>
          <Text fontWeight="bold" mb={2} color="fg.muted">
            Excluded from Quizzes ({skipped.length})
          </Text>
          <VStack align="stretch" gap={2}>
            {skipped.map(render)}
          </VStack>
        </Box>
      )}
    </>
  );
}
