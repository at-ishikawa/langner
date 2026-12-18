import { Badge } from "@chakra-ui/react";
import { MEANING_TO_WORD, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";

const LABEL: Record<string, string> = {
  notebook: WORD_TO_MEANING,
  reverse: MEANING_TO_WORD,
  sentence: WORD_TO_SENTENCE,
  freeform: "Freeform",
  etymology_breakdown: "Etym · Breakdown",
  etymology_assembly: "Etym · Assembly",
  etymology_freeform: "Etym · Freeform",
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
