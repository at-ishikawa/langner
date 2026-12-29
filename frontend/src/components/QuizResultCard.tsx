"use client";

import { Box, Text } from "@chakra-ui/react";
import type { ResultQuizType, WordDetail } from "@/store/quizStore";
import { WordDetailView } from "./WordDetailView";
import { OriginBreakdown, type OriginPartDisplay } from "./OriginBreakdown";
import { PronounceButton } from "./PronounceButton";
import { ResultCardActions, type ResultAction } from "./ResultCardActions";
import { MEANING_TO_WORD, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";
import { SentenceFeedback, type ModelSentence } from "./SentenceFeedback";
import { StatusChip, YourAnswer, type AnswerStatus } from "./YourAnswer";
import { highlightExpression } from "@/lib/highlight";
import type { AttributionInfo } from "./Attribution";
import { FeedbackSources, notebookPageHref, sourceEntries } from "./FeedbackSources";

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
  /** notebookId is the notebook the word was loaded from; the Sources list
   * links to its page, which holds the licenses. */
  notebookId?: string;
  entry: string;
  meaning: string;
  correct: boolean;
  contexts?: string[];
  /** contextSources[i] is where contexts[i] came from (a Word → Meaning
   * card's examples); unset for the author's own sentences. */
  contextSources?: (AttributionInfo | undefined)[];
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
  /** Word → Sentence only: the word as written in its examples, the
   * learner's sentence with its grammar corrected, the note explaining the
   * corrections, and a model sentence from the notebook (see
   * SentenceFeedback). userAnswer is the learner's sentence. */
  originalEntry?: string;
  correctedSentence?: string;
  grammarNote?: string;
  modelSentence?: ModelSentence;
}

const QUIZ_TYPE_LABEL: Record<ResultQuizType, string> = {
  standard: WORD_TO_MEANING,
  reverse: MEANING_TO_WORD,
  freeform: "Freeform",
  sentence: WORD_TO_SENTENCE,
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
  const status: AnswerStatus = item.saveError
    ? "notSaved"
    : item.isSkipped
      ? "excluded"
      : item.correct
        ? "correct"
        : "incorrect";

  const borderColor = {
    correct: "green.emphasized",
    incorrect: "red.emphasized",
    excluded: "border",
    notSaved: "orange.emphasized",
  }[status];

  // A Word → Meaning answer is a meaning, so the expected meaning leads. The
  // expected answer is the bold line and carries nothing else; the grader's
  // reason follows the other side of the card.
  const meaningFirst = item.quizType === "standard";
  const reason = item.reason ? (
    <Text as="span" color="fg.muted" fontStyle="italic" data-testid="result-reason">
      {" — "}
      {item.reason}
    </Text>
  ) : null;
  const wordRow = (
    <Box display="flex" alignItems="center" gap={2} data-testid="result-word">
      <Text fontWeight={meaningFirst ? "normal" : "bold"} flex="1" minW={0}>
        {item.entry}
        {meaningFirst && reason}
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
  );
  // A word whose notebook entry has no meaning says so, instead of leaving
  // the line blank.
  const meaningRow = (
    <Text fontSize="sm" fontWeight={meaningFirst ? "bold" : "normal"} data-testid="result-meaning">
      {item.meaning.trim() ? (
        item.meaning
      ) : (
        <Text as="span" color="fg.muted" fontWeight="normal" data-testid="result-meaning-missing">
          (no meaning in the notebook)
        </Text>
      )}
      {!meaningFirst && reason}
    </Text>
  );

  return (
    <Box
      borderWidth="1px"
      borderColor={borderColor}
      borderRadius="md"
      p={3}
      opacity={item.isSkipped ? 0.7 : 1}
      data-testid="quiz-result-card"
    >
      {/* The mark comes first, at the top of the box, in every direction.
          It marks what the learner typed, never the word. */}
      <Box display="flex" alignItems="center" gap={2} mb={2} data-testid="result-status">
        <StatusChip status={status} />
        {showQuizType && item.quizType && (
          <Text
            fontSize="xs"
            color="fg.muted"
            textTransform="uppercase"
            letterSpacing="wider"
            data-testid="result-quiz-type"
          >
            {QUIZ_TYPE_LABEL[item.quizType]}
          </Text>
        )}
      </Box>
      {item.quizType === "sentence" ? (
        // Word → Sentence: the word and its meaning (what the learner was
        // asked to use), their sentence with its grammar corrections and the
        // usage reason, then a model sentence.
        <Box mb={2}>
          <SentenceFeedback
            entry={item.entry}
            originalEntry={item.originalEntry}
            meaning={item.meaning}
            pronunciation={item.pronunciation}
            sentence={item.userAnswer ?? ""}
            correctedSentence={item.correctedSentence}
            grammarNote={item.grammarNote}
            reason={item.reason}
            correct={item.correct}
            modelSentence={item.modelSentence}
          />
          {item.isOverridden && (
            <Text fontSize="xs" color="fg.muted" fontStyle="italic">
              (overridden)
            </Text>
          )}
        </Box>
      ) : (
        <>
          {/* Then the same order in every direction: (1) the expected answer —
              the meaning for Word → Meaning, the word for Meaning → Word and
              freeform — (2) the other side of the card, (3) the learner's
              answer. */}
          <Box display="flex" flexDirection="column" gap={1} mb={2}>
            {meaningFirst ? meaningRow : wordRow}
            {meaningFirst ? wordRow : meaningRow}
          </Box>

          <Box mb={2}>
            <YourAnswer answer={item.userAnswer ?? ""} overridden={item.isOverridden} />
          </Box>
        </>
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
              {highlightExpression(ctx, [item.entry])}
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

      {/* Where the card's sourced content came from: one collapsed control. */}
      <Box mb={2}>
        <FeedbackSources
          entries={sourceEntries({
            fieldSources: item.wordDetail?.fieldSources,
            examples: item.quizType === "sentence" ? [item.modelSentence?.source] : item.contextSources,
            parts: item.originBreakdown,
          })}
          notebookHref={item.notebookId ? notebookPageHref(item.notebookId, item.entry) : "/learn"}
        />
      </Box>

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
