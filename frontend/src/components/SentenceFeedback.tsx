"use client";

import { Box, Text } from "@chakra-ui/react";
import { GrammarCorrectionBody } from "./GrammarCorrectionBody";
import { PronounceButton } from "./PronounceButton";
import { highlightExpression } from "@/lib/highlight";
import { ExampleAttribution, type AttributionInfo } from "./Attribution";

export interface ModelSentence {
  text: string;
  speaker?: string;
  highlight?: string;
  // source is where the sentence came from; unset for the author's own.
  source?: AttributionInfo;
}

export interface SentenceFeedbackProps {
  entry: string;
  // originalEntry is the word as the notebook spells it in its examples (e.g.
  // "racked up" for "rack up"); it helps bold the word in the model sentence.
  originalEntry?: string;
  meaning: string;
  pronunciation?: string;
  // sentence is what the learner wrote; "" for Don't know.
  sentence: string;
  // correctedSentence is the sentence with its grammar fixed; equal to
  // sentence (or empty) when nothing needed fixing.
  correctedSentence?: string;
  grammarNote?: string;
  // reason explains the usage verdict (correct).
  reason?: string;
  correct: boolean;
  modelSentence?: ModelSentence;
}

// SentenceFeedback is the body of a Word → Sentence feedback box, after the
// correct / incorrect mark the box shows first (QuizResultCard's status chip, or
// FeedbackActions' banner on the Relearn card). It keeps one order everywhere:
//
//  1. the word (bold) and its meaning — what the learner was asked to use;
//  2. the learner's sentence with its grammar corrections (the grammar quiz's
//     correction rendering), then the usage reason;
//  3. a model sentence from the notebook, the word bolded.
export function SentenceFeedback({
  entry,
  originalEntry,
  meaning,
  pronunciation,
  sentence,
  correctedSentence,
  grammarNote,
  reason,
  correct,
  modelSentence,
}: SentenceFeedbackProps) {
  const corrected = correctedSentence?.trim() || sentence;
  const hasCorrection = sentence.trim() !== "" && corrected.trim() !== sentence.trim();
  return (
    <Box display="flex" flexDirection="column" gap={2}>
      <Box data-testid="sentence-word">
        <Box display="flex" alignItems="center" gap={2}>
          {/* The word is the prompt of this mode, so hearing it leaks nothing. */}
          <Text fontWeight="bold">{entry}</Text>
          {pronunciation && (
            <Text fontSize="sm" color="fg.muted" fontFamily="mono">
              /{pronunciation}/
            </Text>
          )}
          <PronounceButton text={entry} />
        </Box>
        <Text fontSize="sm" data-testid="sentence-meaning">
          {meaning.trim() || (
            <Text as="span" color="fg.muted">
              (no meaning in the notebook)
            </Text>
          )}
        </Text>
      </Box>

      <Box data-testid="sentence-yours">
        <GrammarCorrectionBody
          answer={sentence}
          correctAnswer={corrected}
          correct={correct}
          showSuggested={hasCorrection}
          suggestedLabel="Corrected"
          grammarNote={hasCorrection ? grammarNote : undefined}
          grammarNoteLabel="Grammar"
        />
        {reason && (
          <Box data-testid="sentence-reason">
            <Text fontSize="xs" color={correct ? "fg.muted" : "red.fg"} fontWeight="medium">
              {correct ? "Usage" : "Why it's marked incorrect"}
            </Text>
            <Text fontSize="sm">{reason}</Text>
          </Box>
        )}
      </Box>

      {modelSentence && (
        <Box data-testid="sentence-model" borderLeftWidth="3px" borderLeftColor="border" pl={2}>
          <Text fontSize="xs" color="fg.muted">
            Example
          </Text>
          <Text fontSize="sm" fontStyle="italic" color="fg.muted">
            {modelSentence.speaker ? `${modelSentence.speaker}: ` : ""}
            {highlightExpression(modelSentence.text, [originalEntry ?? "", entry], modelSentence.highlight)}
          </Text>
          <ExampleAttribution source={modelSentence.source} />
        </Box>
      )}
    </Box>
  );
}
