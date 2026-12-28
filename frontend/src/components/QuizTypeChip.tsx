import { Badge } from "@chakra-ui/react";
import { FREE_PRACTICE, MEANING_TO_WORD, WORD_ROOTS, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";

const LABEL: Record<string, string> = {
  notebook: WORD_TO_MEANING,
  reverse: MEANING_TO_WORD,
  sentence: WORD_TO_SENTENCE,
  freeform: FREE_PRACTICE,
  etymology_breakdown: WORD_ROOTS,
  etymology_assembly: WORD_ROOTS,
  etymology_freeform: WORD_ROOTS,
  grammar: "Grammar",
};

const PALETTE: Record<string, string> = {
  notebook: "blue",
  reverse: "purple",
  sentence: "cyan",
  freeform: "teal",
  etymology_breakdown: "orange",
  etymology_assembly: "orange",
  etymology_freeform: "orange",
  grammar: "pink",
};

export function QuizTypeChip({ quizType }: { quizType: string }) {
  const label = LABEL[quizType] ?? quizType;
  const palette = PALETTE[quizType] ?? "gray";
  return (
    <Badge colorPalette={palette} size="sm" data-testid={`quiz-type-chip-${quizType}`}>
      {label}
    </Badge>
  );
}
