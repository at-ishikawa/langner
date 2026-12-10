"use client";

import { Box, Text } from "@chakra-ui/react";
import type { ResultQuizType, WordDetail } from "@/store/quizStore";
import { WordDetailView } from "./WordDetailView";
import { OriginBreakdown, type OriginPartDisplay } from "./OriginBreakdown";
import { PronounceButton } from "./PronounceButton";
import { ResultCardActions, type ResultAction } from "./ResultCardActions";
import { MEANING_TO_WORD, WORD_TO_MEANING } from "@/lib/quizTypeLabels";

export type { OriginPartDisplay };

export interface ResultItem {
  /** index into the store's result array for quizType (results,
   * reverseResults or freeformResults). */
  index: number;
  key: string;
  /** quizType is the quiz type this answer was graded and logged under. The
   * per-item actions (Mark as correct, Undo, Exclude, Resume) send it, so in a
   * combined Standard + Reverse session each item keeps its own type. Unset
   * for grammar items, which have their own actions. */
  quizType?: ResultQuizType;
  entry: string;
  meaning: string;
  correct: boolean;
  contexts?: string[];
  noteId?: bigint;
  /** senseId is the stable source-entry identity echoed from the Submit
   * response. Threaded back into OverrideAnswer/UndoOverrideAnswer so the
   * override targets the exact sense the card came from. */
  senseId?: string;
  learnedAt?: string;
  /** attemptId identifies the saved attempt for Mark as correct / incorrect
   * and Undo; without it (an unsaved answer) those buttons aren't shown. */
  attemptId?: bigint;
  isOverridden?: boolean;
  isSkipped?: boolean;
  originalCorrect: boolean;
  /** originBreakdown lists the word's etymology origins with their meanings.
   * Shown for any vocabulary word that carries etymology data — the origin of
   * the word is surfaced in feedback like every other vocabulary detail. */
  originBreakdown?: OriginPartDisplay[];
  userAnswer?: string;
  images?: string[];
  reason?: string;
  pronunciation?: string;
  partOfSpeech?: string;
  /** Full word detail (origin prose, synonyms, antonyms, memo). Origin parts
   * are rendered via originBreakdown — the wordDetail passed to
   * WordDetailView has its originParts stripped to avoid duplication. */
  wordDetail?: WordDetail;
  /** saveError is the server's message that this answer was NOT saved —
   * plain words and an error code, shown as is. Such an answer was not
   * graded: it is shown as "Not saved" with the message, never as
   * correct/incorrect, and has nothing to override or exclude. */
  saveError?: string;
}

type StatusKind = "correct" | "incorrect" | "skipped" | "notSaved";

interface StatusChipProps {
  kind: StatusKind;
}

function StatusChip({ kind }: StatusChipProps) {
  const styles = {
    correct: { bg: "green.subtle", color: "green.fg", glyph: "✓", label: "Correct" },
    incorrect: { bg: "red.subtle", color: "red.fg", glyph: "✗", label: "Incorrect" },
    skipped: { bg: "gray.subtle", color: "gray.fg", glyph: "—", label: "Excluded" },
    notSaved: { bg: "orange.subtle", color: "orange.fg", glyph: "!", label: "Not saved" },
  }[kind];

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

const QUIZ_TYPE_LABEL: Record<ResultQuizType, string> = {
  standard: WORD_TO_MEANING,
  reverse: MEANING_TO_WORD,
  freeform: "Freeform",
};

interface QuizResultCardProps {
  item: ResultItem;
  /** showQuizType labels the card with its direction — set in a combined
   * Standard + Reverse session, where the results mix both. */
  showQuizType?: boolean;
  onOverride: ResultAction;
  onUndo: ResultAction;
  onSkip: ResultAction;
  onResume: ResultAction;
}

export function QuizResultCard({
  item,
  showQuizType,
  onOverride,
  onUndo,
  onSkip,
  onResume,
}: QuizResultCardProps) {
  const statusKind: StatusKind = item.saveError
    ? "notSaved"
    : item.isSkipped
      ? "skipped"
      : item.correct
        ? "correct"
        : "incorrect";

  const borderColor = {
    correct: "green.emphasized",
    incorrect: "red.emphasized",
    skipped: "border",
    notSaved: "orange.emphasized",
  }[statusKind];

  const leadWithAnswer = item.quizType === "standard";

  // "Your answer" chip styling
  const answerChipBg = item.saveError ? "bg.muted" : item.correct ? "green.subtle" : "red.subtle";
  const answerChipBorder = item.saveError ? "border" : item.correct ? "green.emphasized" : "red.emphasized";
  const answerIcon = item.saveError ? "?" : item.correct ? "✓" : "✗";
  const answerIconColor = item.saveError ? "fg.muted" : item.correct ? "green.fg" : "red.fg";

  return (
    <Box
      borderWidth="1px"
      borderColor={borderColor}
      borderRadius="md"
      p={3}
      opacity={item.isSkipped ? 0.7 : 1}
    >
      {/* Header: status chip (left), entry, pron/POS (right) */}
      {showQuizType && item.quizType && (
        <Text
          fontSize="xs"
          color="fg.muted"
          textTransform="uppercase"
          letterSpacing="wider"
          mb={1}
          data-testid="result-quiz-type"
        >
          {QUIZ_TYPE_LABEL[item.quizType]}
        </Text>
      )}
      {/* A Word → Meaning answer is the typed MEANING, so the card leads with
          it and its mark; the word it was for follows. In the other quizzes
          the learner typed (or recalled) the word itself. */}
      {leadWithAnswer && (
        <Box display="flex" alignItems="center" gap={2} mb={1} data-testid="result-typed-meaning">
          <StatusChip kind={statusKind} />
          <Text fontWeight="bold" flex="1" minW={0} css={{ overflowWrap: "anywhere" }}>
            {item.userAnswer ? <>&ldquo;{item.userAnswer}&rdquo;</> : "(no answer)"}
            {item.isOverridden && (
              <Text as="span" fontSize="xs" color="fg.muted" fontStyle="italic" fontWeight="normal">
                {" "}(overridden)
              </Text>
            )}
          </Text>
        </Box>
      )}
      <Box display="flex" alignItems="center" gap={2} mb={2}>
        {leadWithAnswer ? (
          <Text fontSize="sm" color="fg.muted" flexShrink={0}>
            for:
          </Text>
        ) : (
          <StatusChip kind={statusKind} />
        )}
        <Text fontWeight={leadWithAnswer ? "semibold" : "bold"} flex="1" minW={0}>
          {item.entry}
          {!leadWithAnswer && item.isOverridden && (
            <Text as="span" fontSize="xs" color="fg.muted" fontStyle="italic" fontWeight="normal">
              {" "}(overridden)
            </Text>
          )}
        </Text>
        {/* The entry (headword) is always revealed on this result card, so
            playing its pronunciation leaks nothing. An unsaved reverse answer
            has no entry (the server couldn't find its card). */}
        {item.entry && <PronounceButton text={item.entry} />}

        {(item.pronunciation || item.partOfSpeech) && (
          <Text fontSize="xs" color="fg.muted" flexShrink={0}>
            {[
              item.pronunciation && `/${item.pronunciation}/`,
              item.partOfSpeech,
            ].filter(Boolean).join(" · ")}
          </Text>
        )}
      </Box>

      {/* Meaning (primary). Reason is appended with em-dash in italic muted. */}
      <Text fontSize="sm" mb={2}>
        {leadWithAnswer && (
          <Text as="span" fontSize="xs" color="fg.muted">
            expected ·{" "}
          </Text>
        )}
        {item.meaning}
        {item.reason && (
          <Text as="span" color="fg.muted" fontStyle="italic">
            {" — "}
            {item.reason}
          </Text>
        )}
      </Text>

      {/* Your-answer chip (a Word → Meaning answer already leads the card) */}
      {!leadWithAnswer && item.userAnswer && (
        <Box
          display="inline-flex"
          alignItems="center"
          gap={2}
          px={2}
          py={1}
          mb={2}
          borderWidth="1px"
          borderColor={answerChipBorder}
          borderRadius="md"
          bg={answerChipBg}
          maxW="full"
        >
          <Text as="span" fontSize="xs" fontWeight="bold" color={answerIconColor}>
            {answerIcon}
          </Text>
          <Text fontSize="sm" color="fg.muted">
            <Text as="span" fontSize="xs">your answer · </Text>
            <Text as="span" color="fg">&ldquo;{item.userAnswer}&rdquo;</Text>
          </Text>
        </Box>
      )}

      {/* Context: italic with a left-accent border */}
      {item.contexts && item.contexts.length > 0 && (
        <Box
          borderLeftWidth="3px"
          borderLeftColor="border"
          pl={2}
          mb={2}
        >
          {item.contexts.map((ctx, i) => (
            <Text key={i} fontSize="sm" fontStyle="italic" color="fg.muted">
              {ctx}
            </Text>
          ))}
        </Box>
      )}

      {/* Images */}
      {item.images && item.images.length > 0 && (
        <Box display="flex" gap={2} mb={2} flexWrap="wrap">
          {item.images.map((src, i) => (
            <img key={i} src={src} alt="" style={{ maxHeight: "150px", borderRadius: "4px" }} />
          ))}
        </Box>
      )}

      {/* Origin breakdown — shown for any vocabulary word that carries etymology
          data, so the origin of the word is surfaced in feedback — with the
          word's own note (how it got its meaning from its root) as written. */}
      {item.originBreakdown && item.originBreakdown.length > 0 && (
        <Box mb={2}>
          <Text fontSize="xs" color="fg.muted" mb={1}>Etymology</Text>
          <OriginBreakdown parts={item.originBreakdown} />
          {item.wordDetail?.note && (
            <Text data-testid="word-note" fontSize="sm" color="fg.muted" mt={1} whiteSpace="pre-wrap">
              {item.wordDetail.note}
            </Text>
          )}
        </Box>
      )}

      {/* Extra word details (origin prose, synonyms, antonyms, memo). Origin
          parts are stripped so WordDetailView doesn't render the etymology
          section a second time. */}
      {item.wordDetail && (
        <Box mb={3}>
          <WordDetailView wordDetail={{ ...item.wordDetail, originParts: undefined }} />
        </Box>
      )}

      {/* Footer: Mark as correct/Incorrect, Undo when overridden, Exclude/Resume.
          An unsaved answer has nothing to act on, so it shows why instead. */}
      {item.saveError ? (
        <Text role="alert" color="red.fg" fontSize="sm">
          {item.saveError}
        </Text>
      ) : (
        <ResultCardActions item={item} onOverride={onOverride} onUndo={onUndo} onSkip={onSkip} onResume={onResume} />
      )}
    </Box>
  );
}
