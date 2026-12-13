"use client";

import { useRef, useState, type DragEvent, type KeyboardEvent } from "react";
import { Box, Button, Input, Spinner, Text, VStack } from "@chakra-ui/react";
import { Code, ConnectError } from "@connectrpc/connect";
import {
  quizClient,
  messageForActionError,
  messageForRpcError,
  type RootFamilyKey,
  type RootFamilyRound,
} from "@/lib/client";
import RootFamilyFeedback, { type RootFamilyRoundResult } from "@/components/RootFamilyFeedback";

// RootFamilyRoundCard runs one round of the Root Family quiz:
//
//   1. Sort — tap a word, then tap a group (or drag it on a desktop). Words can
//      be moved until the round is checked. Meanings are never shown here.
//   2. Name — each group with words gets "What does the shared root mean?".
//   3. Feedback — after the server graded AND saved the round.
//
// The screen only moves to the feedback once the server confirmed the round;
// a failed submit shows its error (with its code) and stays on step 2.
//
// In Relearn (relearnTargets set) the same round re-drills recently missed root
// families: it is graded by SubmitRelearnRootFamilyRound, which saves nothing,
// and its feedback has no Exclude and no schedule (see RootFamilyFeedback).

const NOT_RELATED = -1;

// llmKeyCodes are the statuses the server uses for a missing, invalid or
// exhausted grader key (server.mapGradeError); their message says to fix the
// key in Settings.
const llmKeyCodes = new Set([Code.FailedPrecondition, Code.Unauthenticated, Code.ResourceExhausted]);

// submitErrorMessage is what a failed submit shows: the grader-key message
// for a key problem, else the server's coded message — never an uncoded
// error's internals.
function submitErrorMessage(err: unknown): string {
  const fallback = "Couldn't save this round.";
  if (err instanceof ConnectError && llmKeyCodes.has(err.code)) return messageForRpcError(err, fallback);
  return messageForActionError(err, fallback);
}

type Step = "sort" | "name" | "feedback";

export function groupLabel(group: number): string {
  return group === NOT_RELATED ? "Not related" : `Group ${group + 1}`;
}

interface Props {
  round: RootFamilyRound;
  // nextLabel names the button after the feedback; onNext gets the graded round.
  nextLabel: string;
  onNext: (result: RootFamilyRoundResult) => void;
  // relearnTargets marks a Relearn round: the families being relearned (the
  // others are companions). relearnNotebookNames names the round's notebooks.
  relearnTargets?: RootFamilyKey[];
  relearnNotebookNames?: Record<string, string>;
}

export default function RootFamilyRoundCard({ round, nextLabel, onNext, relearnTargets, relearnNotebookNames }: Props) {
  const groupCount = round.families.length;
  // placement maps a word to its group index (NOT_RELATED for "Not related");
  // an unplaced word has no entry.
  const [placement, setPlacement] = useState<Record<string, number>>({});
  const [selected, setSelected] = useState<string | null>(null);
  const [meanings, setMeanings] = useState<string[]>(() => Array(groupCount).fill(""));
  const [step, setStep] = useState<Step>("sort");
  const [submitting, setSubmitting] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [result, setResult] = useState<RootFamilyRoundResult | null>(null);
  const dragging = useRef<string | null>(null);

  const unplaced = round.words.filter((w) => placement[w] === undefined);
  const wordsIn = (group: number) => round.words.filter((w) => placement[w] === group);
  const allPlaced = unplaced.length === 0;

  const place = (word: string, group: number | null) => {
    setPlacement((prev) => {
      const next = { ...prev };
      if (group === null) delete next[word];
      else next[word] = group;
      return next;
    });
    setSelected(null);
  };

  const onTarget = (group: number | null) => {
    if (selected !== null) place(selected, group);
  };

  const onDrop = (group: number | null) => (e: DragEvent) => {
    e.preventDefault();
    const word = dragging.current ?? e.dataTransfer?.getData("text/plain");
    dragging.current = null;
    if (word && round.words.includes(word)) place(word, group);
  };

  const onTargetKey = (group: number | null) => (e: KeyboardEvent) => {
    if (e.key === "Enter" || e.key === " ") {
      e.preventDefault();
      onTarget(group);
    }
  };

  const submit = async () => {
    setSubmitting(true);
    setError(null);
    try {
      const req = {
        families: round.families,
        groups: Array.from({ length: groupCount }, (_, g) => ({
          words: wordsIn(g),
          meaning: wordsIn(g).length > 0 ? meanings[g].trim() : "",
        })),
        notRelated: wordsIn(NOT_RELATED),
      };
      // The Roots quiz sends the round's targets back: only they are saved.
      const res = relearnTargets
        ? await quizClient.submitRelearnRootFamilyRound(req)
        : await quizClient.submitRootFamilyRound({ ...req, targets: round.targets });
      setResult(res);
      setStep("feedback");
    } catch (e) {
      setError(submitErrorMessage(e));
    } finally {
      setSubmitting(false);
    }
  };

  const chip = (word: string) => {
    const isSelected = selected === word;
    return (
      <Box
        as="button"
        key={word}
        draggable={step === "sort"}
        onDragStart={(e: DragEvent) => {
          dragging.current = word;
          e.dataTransfer?.setData("text/plain", word);
        }}
        onClick={(e) => {
          e.stopPropagation();
          setSelected(isSelected ? null : word);
        }}
        aria-pressed={isSelected}
        px={3}
        py={1.5}
        borderRadius="full"
        borderWidth="1px"
        borderColor={isSelected ? "brand.solid" : "border"}
        bg={isSelected ? "brand.solid" : "panel"}
        color={isSelected ? "brand.contrast" : "fg"}
        fontSize="sm"
        cursor="grab"
        maxW="full"
        css={{ overflowWrap: "anywhere" }}
      >
        {word}
      </Box>
    );
  };

  const target = (group: number | null, title: string, words: string[]) => (
    <Box
      role="group"
      aria-label={title}
      tabIndex={0}
      onClick={() => onTarget(group)}
      onKeyDown={onTargetKey(group)}
      onDragOver={(e: DragEvent) => e.preventDefault()}
      onDrop={onDrop(group)}
      p={3}
      minH="64px"
      borderWidth="1px"
      borderStyle={group === null ? "solid" : "dashed"}
      borderColor={selected !== null ? "brand.solid" : "border"}
      borderRadius="lg"
      bg={group === null ? "transparent" : "bg.subtle"}
      cursor={selected !== null ? "pointer" : "default"}
    >
      <Text fontSize="xs" fontWeight="semibold" color="fg.muted" mb={2}>
        {title}
      </Text>
      <Box display="flex" flexWrap="wrap" gap={2}>
        {words.map(chip)}
      </Box>
    </Box>
  );

  if (step === "feedback" && result) {
    return (
      <VStack align="stretch" gap={4}>
        <RootFamilyFeedback
          result={result}
          relearnTargets={relearnTargets}
          relearnNotebookNames={relearnNotebookNames}
          onChange={(update) => setResult((prev) => (prev ? update(prev) : prev))}
        />
        <Button colorPalette="brand" w="full" onClick={() => onNext(result)}>
          {nextLabel}
        </Button>
      </VStack>
    );
  }

  if (step === "name") {
    const namedGroups = Array.from({ length: groupCount }, (_, g) => g).filter((g) => wordsIn(g).length > 0);
    return (
      <VStack align="stretch" gap={4}>
        <Text fontSize="sm" color="fg.muted">
          Name each group: what does the root its words share mean?
        </Text>
        {namedGroups.map((g) => (
          <Box key={g} p={3} bg="panel" borderWidth="1px" borderColor="border" borderRadius="lg">
            <Text fontSize="xs" fontWeight="semibold" color="fg.muted">
              {groupLabel(g)}
            </Text>
            <Text mb={2} css={{ overflowWrap: "anywhere" }}>
              {wordsIn(g).join(", ")}
            </Text>
            <Input
              aria-label={`What does the shared root of ${groupLabel(g)} mean?`}
              placeholder="What does the shared root mean?"
              value={meanings[g]}
              disabled={submitting}
              onChange={(e) =>
                setMeanings((prev) => prev.map((m, i) => (i === g ? e.target.value : m)))
              }
            />
          </Box>
        ))}
        {wordsIn(NOT_RELATED).length > 0 && (
          <Text fontSize="sm" color="fg.muted" css={{ overflowWrap: "anywhere" }}>
            Not related: {wordsIn(NOT_RELATED).join(", ")}
          </Text>
        )}
        {error && (
          <Text role="alert" color="red.fg">
            {error}
          </Text>
        )}
        {/* The primary action is on the left, going back on the right (the
            ui-consistency skill). */}
        <Box display="flex" gap={2}>
          <Button colorPalette="brand" flex={1} disabled={submitting} onClick={submit}>
            {submitting ? <Spinner size="sm" /> : "Check answers"}
          </Button>
          <Button variant="outline" flex={1} disabled={submitting} onClick={() => setStep("sort")}>
            Back to sorting
          </Button>
        </Box>
      </VStack>
    );
  }

  return (
    <VStack align="stretch" gap={3}>
      <Text fontSize="sm" color="fg.muted">
        Sort these words into {groupCount} {groupCount === 1 ? "group" : "groups"} by the root they share
        {round.hasNotRelatedGroup ? ', and put the ones that only look related in "Not related"' : ""}. Tap a
        word, then tap a group.
      </Text>
      {target(null, "Words to sort", unplaced)}
      {Array.from({ length: groupCount }, (_, g) => (
        <Box key={g}>{target(g, groupLabel(g), wordsIn(g))}</Box>
      ))}
      {round.hasNotRelatedGroup && target(NOT_RELATED, groupLabel(NOT_RELATED), wordsIn(NOT_RELATED))}
      <Button colorPalette="brand" w="full" disabled={!allPlaced} onClick={() => setStep("name")}>
        Next: name the groups
      </Button>
    </VStack>
  );
}
