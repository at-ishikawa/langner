"use client";

import { Box, Text } from "@chakra-ui/react";
import type { GrammarResultState } from "@/store/grammarStore";
import { grammarResultToItem } from "@/lib/grammarResultItems";
import { GrammarCorrectionBody } from "@/components/GrammarCorrectionBody";
import { ResultCardActions, type ResultAction } from "@/components/ResultCardActions";

// GrammarFeedbackCard replaces the shared vocabulary card for grammar results.
// The vocabulary card shows a short word + meaning; grammar answers are full
// sentences that differ from the correction by only a word or two, so three
// unlabeled near-identical lines were impossible to tell apart. This card
// adds the status header + override/skip footer around GrammarCorrectionBody,
// which does the labelled-lines + diff rendering (shared with the Relearn
// Quiz's grammar card).

const STATUS = {
  correct: { bg: "green.subtle", color: "green.fg", glyph: "✓", label: "Correct", border: "green.emphasized" },
  incorrect: { bg: "red.subtle", color: "red.fg", glyph: "✗", label: "Incorrect", border: "red.emphasized" },
  skipped: { bg: "gray.subtle", color: "gray.fg", glyph: "—", label: "Excluded", border: "border" },
  notSaved: { bg: "orange.subtle", color: "orange.fg", glyph: "!", label: "Not saved", border: "orange.emphasized" },
} as const;

function statusOf(r: GrammarResultState): keyof typeof STATUS {
  if (r.saveError) return "notSaved";
  if (r.isSkipped) return "skipped";
  return r.correct ? "correct" : "incorrect";
}

interface GrammarFeedbackCardProps {
  result: GrammarResultState;
  index: number;
  onOverride: ResultAction;
  onUndo: ResultAction;
  onSkip: ResultAction;
  onResume: ResultAction;
}

export function GrammarFeedbackCard({
  result,
  index,
  onOverride,
  onUndo,
  onSkip,
  onResume,
}: GrammarFeedbackCardProps) {
  const s = STATUS[statusOf(result)];
  const item = grammarResultToItem(result, index);

  return (
    <Box
      borderWidth="1px"
      borderColor={s.border}
      borderRadius="md"
      p={3}
      opacity={result.isSkipped ? 0.75 : 1}
    >
      {/* Header: status + category */}
      <Box display="flex" alignItems="center" gap={2} mb={2}>
        <Box
          bg={s.bg}
          px={2}
          py={0.5}
          borderRadius="full"
          display="inline-flex"
          alignItems="center"
          gap={1}
          flexShrink={0}
        >
          <Text as="span" fontSize="xs" fontWeight="bold" color={s.color}>
            {s.glyph}
          </Text>
          <Text as="span" fontSize="xs" fontWeight="medium" color={s.color}>
            {s.label}
          </Text>
        </Box>
        {result.isOverridden && (
          <Text as="span" fontSize="xs" color="fg.muted" fontStyle="italic">
            (overridden)
          </Text>
        )}
        {result.category && (
          <Text fontSize="xs" color="fg.muted" ml="auto">
            {result.category}
          </Text>
        )}
      </Box>

      {/* An unsaved blank was not graded: there is no correction to compare
          and nothing to override or exclude, so the card says why instead. */}
      {result.saveError ? (
        <>
          <Text fontSize="sm" mb={1}>
            <Text as="span" color="fg.muted">Mistake · </Text>
            {result.incorrect}
          </Text>
          {result.answer && (
            <Text fontSize="sm" mb={1}>
              <Text as="span" color="fg.muted">You wrote · </Text>
              {result.answer}
            </Text>
          )}
          <Text role="alert" color="red.fg" fontSize="sm">
            This answer was not saved: {result.saveError}
          </Text>
        </>
      ) : (
        <>
          <GrammarCorrectionBody
            incorrect={result.incorrect}
            answer={result.answer}
            correctAnswer={result.correctAnswer}
            correct={result.correct}
            isSkipped={result.isSkipped}
            assessment={result.assessment}
            grammarNote={result.reason}
          />

          {/* Footer actions — shared with QuizResultCard so override/skip reuse the
              same RPCs and fail visibly on the card. */}
          <ResultCardActions item={item} onOverride={onOverride} onUndo={onUndo} onSkip={onSkip} onResume={onResume} />
        </>
      )}
    </Box>
  );
}
