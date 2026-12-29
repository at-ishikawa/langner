"use client";

import { useState } from "react";
import { Box, Button, Spinner, Text, VStack } from "@chakra-ui/react";
import {
  quizClient,
  messageForActionError,
  type RootFamilyKey,
  type RootFamilyLookAlikeResult,
  type RootFamilyOverrideValues,
  type RootFamilyResult,
} from "@/lib/client";
import { PronounceButton } from "@/components/PronounceButton";
import { RootPronounceButton } from "@/components/RootPronounceButton";
import { rootFamilyKeyId } from "@/lib/rootFamily";
import { OriginBreakdown } from "@/components/OriginBreakdown";
import { FeedbackSources, sourceEntries } from "@/components/FeedbackSources";

// RootFamilyMark is what Undo restores after a family's meaning was marked:
// the verdict before the mark and, in the Roots quiz, the saved values.
export interface RootFamilyMark {
  meaningCorrect: boolean;
  saved?: RootFamilyOverrideValues;
}

// RootFamilyRoundResult is a graded round, from the Roots quiz or Relearn,
// with what the learner did on its cards since: marks (by family index, the
// mark Undo restores) and excluded (by family index). This lives with the
// result — not in a card — so every screen showing the round (the session's
// feedback, the summary) shows the same Undo / Resume.
export interface RootFamilyRoundResult {
  families: RootFamilyResult[];
  lookAlikes: RootFamilyLookAlikeResult[];
  marks?: Record<number, RootFamilyMark>;
  excluded?: Record<number, boolean>;
}

// RoundUpdate changes a round result; it gets the latest one, so two cards
// changing at once don't overwrite each other.
export type RoundUpdate = (prev: RootFamilyRoundResult) => RootFamilyRoundResult;

// FamilyPatch is one card's change: its family result, its mark (null clears
// it), whether it is excluded.
interface FamilyPatch {
  family?: RootFamilyResult;
  mark?: RootFamilyMark | null;
  excluded?: boolean;
}

function patchRound(prev: RootFamilyRoundResult, index: number, patch: FamilyPatch): RootFamilyRoundResult {
  const marks = { ...(prev.marks ?? {}) };
  if (patch.mark === null) delete marks[index];
  else if (patch.mark) marks[index] = patch.mark;
  const excluded = { ...(prev.excluded ?? {}) };
  if (patch.excluded !== undefined) excluded[index] = patch.excluded;
  const families = patch.family ? prev.families.map((f, i) => (i === index ? patch.family! : f)) : prev.families;
  return { ...prev, families, marks, excluded };
}

// RootFamilyFeedback shows a graded round: one card per root family — the
// root, ✓/✗ for the sort and for the meaning, and EVERY word of the family with
// its meaning, origin breakdown and own note — how it got its meaning from the
// root, shown as written (study only, not graded) — the misplaced ones marked
// with where they were put — then the look-alikes. Each card has its own Exclude action, a
// deliberate "stop quizzing this root family" that is separate from answering
// wrong; its state changes only after the server confirmed it.
//
// Each card can flip its MEANING verdict — "Mark as correct" / "Mark as
// incorrect", then "Undo" — never the sort verdict; the overall verdict is
// sorted AND meaning, so a meaning marked correct on a wrong sort stays wrong
// overall ("sorting"). In the Roots quiz the flip is saved
// (OverrideRootFamilyMeaning / UndoRootFamilyOverride on the result's
// attempt_id) and shows only after the server confirmed it. In Relearn it is
// local state only — no RPC, nothing written — and drives the in-session
// re-queue through onChange.
//
// In the Roots quiz only the round's targets are saved (family.counted); a
// companion — a family that isn't due, there so the sort is meaningful — is
// labeled "Companion — not counted." and has no schedule and nothing to mark.
//
// In Relearn (relearnTargets set) nothing was saved: a card has no Exclude
// (Relearn never excludes) and no schedule. It says instead whether the family
// clears or comes back this session, or that it is a companion whose result is
// not counted.

// placedLabel names the group a word was put in: placed_group is 1-based and 0
// means "Not related".
function placedLabel(placedGroup: number): string {
  return placedGroup === 0 ? "Not related" : `Group ${placedGroup}`;
}

function Mark({ ok, label }: { ok: boolean; label: string }) {
  return (
    <Text as="span" fontSize="sm" fontWeight="semibold" color={ok ? "green.fg" : "red.fg"}>
      {ok ? "✓" : "✗"} {label}
    </Text>
  );
}

// RelearnFamilyRole is a family's part in a Relearn round: a target, or a
// companion — from another notebook than the targets (borrowedFrom names it)
// or from theirs.
interface RelearnFamilyRole {
  isTarget: boolean;
  borrowedFrom?: string;
}

// relearnStatus is what a Relearn feedback card says about its family.
function relearnStatus(family: RootFamilyResult, role: RelearnFamilyRole): string {
  if (!role.isTarget) {
    return role.borrowedFrom ? `Companion from ${role.borrowedFrom} — not counted.` : "Companion — not counted.";
  }
  return family.correct ? "Relearned — cleared for this session." : "Comes back later this session.";
}

// overallLabel names the overall verdict and, when wrong, what was wrong.
function overallLabel(family: RootFamilyResult): string {
  if (family.correct) return "Correct";
  if (!family.sortedCorrectly && !family.meaningCorrect) return "Incorrect — sorting and meaning";
  return family.sortedCorrectly ? "Incorrect — meaning" : "Incorrect — sorting";
}

// withMeaning is the family with its meaning verdict set and the overall
// verdict recomputed (sorted AND meaning).
function withMeaning(family: RootFamilyResult, meaningCorrect: boolean): RootFamilyResult {
  return { ...family, meaningCorrect, correct: family.sortedCorrectly && meaningCorrect };
}

function FamilyCard({
  family,
  flipped,
  excluded,
  relearn,
  onChange,
}: {
  family: RootFamilyResult;
  // flipped is set once the meaning was marked: what Undo restores (the saved
  // values in the Roots quiz, the graded verdict in Relearn).
  flipped?: RootFamilyMark;
  excluded: boolean;
  relearn?: RelearnFamilyRole;
  onChange: (patch: FamilyPatch) => void;
}) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);
  const [marking, setMarking] = useState(false);
  // In Relearn only a target can be marked: a companion is not counted.
  const canMark = relearn ? relearn.isTarget : family.attemptId > BigInt(0);

  const mark = async () => {
    setError(null);
    if (relearn) {
      onChange({ family: withMeaning(family, !family.meaningCorrect), mark: { meaningCorrect: family.meaningCorrect } });
      return;
    }
    setMarking(true);
    try {
      const res = await quizClient.overrideRootFamilyMeaning({ attemptId: family.attemptId, markCorrect: !family.meaningCorrect });
      onChange({
        family: { ...withMeaning(family, res.meaningCorrect), correct: res.correct, nextReviewDate: res.nextReviewDate },
        mark: { meaningCorrect: family.meaningCorrect, saved: res.original },
      });
    } catch (e) {
      setError(messageForActionError(e, "Couldn't change this answer."));
    } finally {
      setMarking(false);
    }
  };

  const undo = async () => {
    if (!flipped) return;
    setError(null);
    if (relearn || !flipped.saved) {
      onChange({ family: withMeaning(family, flipped.meaningCorrect), mark: null });
      return;
    }
    setMarking(true);
    try {
      const res = await quizClient.undoRootFamilyOverride({ attemptId: family.attemptId, original: flipped.saved });
      onChange({
        family: { ...withMeaning(family, res.meaningCorrect), correct: res.correct, nextReviewDate: res.nextReviewDate },
        mark: null,
      });
    } catch (e) {
      setError(messageForActionError(e, "Couldn't undo this change."));
    } finally {
      setMarking(false);
    }
  };

  const toggleExclude = async () => {
    setBusy(true);
    setError(null);
    try {
      if (excluded) {
        await quizClient.resumeRootFamily({ key: family.key });
      } else {
        await quizClient.excludeRootFamily({ key: family.key });
      }
      onChange({ excluded: !excluded });
    } catch (e) {
      setError(
        messageForActionError(e, excluded ? "Couldn't resume this root family." : "Couldn't exclude this root family."),
      );
    } finally {
      setBusy(false);
    }
  };

  return (
    <Box
      data-testid="root-family-feedback"
      p={4}
      bg="panel"
      borderWidth="1px"
      borderColor={family.correct ? "green.muted" : "red.muted"}
      borderRadius="lg"
    >
      <Box display="flex" justifyContent="space-between" alignItems="baseline" gap={2} flexWrap="wrap">
        <Box display="flex" alignItems="center" gap={1} flexWrap="wrap" minW={0}>
          <Text fontWeight="bold" fontSize="lg" css={{ overflowWrap: "anywhere" }}>
            {family.origin}{" "}
            <Text as="span" fontSize="sm" fontWeight="normal" color="fg.muted">
              {family.language}
            </Text>
          </Text>
          <RootPronounceButton text={family.origin} language={family.language} />
        </Box>
        <Text fontSize="xs" color="fg.muted">
          {family.matchedGroup > 0 ? `Your ${placedLabel(family.matchedGroup)}` : "No group matched"}
        </Text>
      </Box>
      <Text>“{family.meaning}”</Text>
      {(family.englishForms.length > 0 || family.forms.length > 0) && (
        <Box display="flex" flexWrap="wrap" gap={1} mt={1}>
          {[...family.englishForms, ...family.forms].map((f) => (
            <Text
              as="span"
              key={f}
              px={2}
              borderRadius="full"
              borderWidth="1px"
              borderColor="border"
              fontSize="xs"
              fontFamily="mono"
            >
              {f}
            </Text>
          ))}
        </Box>
      )}
      {family.note && (
        <Box mt={1}>
          <Text fontSize="sm" color="fg.muted">
            {family.note}
          </Text>
        </Box>
      )}

      <Box display="flex" gap={4} mt={3} flexWrap="wrap" alignItems="center">
        <Mark ok={family.sortedCorrectly} label="Sorted" />
        <Mark ok={family.meaningCorrect} label="Meaning" />
        {canMark && (
          <Button size="xs" variant="outline" disabled={marking} onClick={flipped ? undo : mark}>
            {marking ? <Spinner size="xs" /> : flipped ? "Undo" : family.meaningCorrect ? "Mark as incorrect" : "Mark as correct"}
          </Button>
        )}
      </Box>
      <Box mt={1} data-testid="root-family-overall">
        <Mark ok={family.correct} label={overallLabel(family)} />
      </Box>
      <Text fontSize="sm" mt={1} css={{ overflowWrap: "anywhere" }}>
        You wrote: {family.meaningAnswer ? `“${family.meaningAnswer}”` : "(nothing)"} · Root meaning: “{family.meaning}”
      </Text>
      {!family.meaningCorrect && family.meaningReason && (
        <Text fontSize="xs" color="fg.muted">
          {family.meaningReason}
        </Text>
      )}

      <Text fontSize="xs" fontWeight="semibold" color="fg.muted" mt={3} mb={1}>
        All words from this root
      </Text>
      <VStack align="stretch" gap={1}>
        {family.members.map((m) => {
          const misplaced = m.inRound && !m.placedCorrectly;
          return (
            <Box
              key={m.word}
              data-misplaced={misplaced ? "true" : undefined}
              px={2}
              py={1}
              borderRadius="md"
              bg={misplaced ? "red.subtle" : "transparent"}
            >
              <Box display="flex" alignItems="center" gap={1} flexWrap="wrap">
                <Text fontWeight="semibold" css={{ overflowWrap: "anywhere" }}>
                  {m.word}
                </Text>
                <PronounceButton text={m.word} />
                {!m.inRound && (
                  <Text as="span" fontSize="xs" color="fg.muted">
                    (not in this round)
                  </Text>
                )}
              </Box>
              <Text fontSize="sm" color="fg.muted" css={{ overflowWrap: "anywhere" }}>
                {m.meaning}
              </Text>
              {(m.parts ?? []).length > 0 && <OriginBreakdown parts={m.parts} />}
              {m.note && (
                <Text data-testid="root-family-member-note" fontSize="sm" color="fg.muted" mt={1} css={{ overflowWrap: "anywhere" }}>
                  {m.note}
                </Text>
              )}
              {misplaced && (
                <Text fontSize="xs" color="red.fg">
                  You put it in {placedLabel(m.placedGroup)}; it belongs to {family.origin}.
                </Text>
              )}
            </Box>
          );
        })}
      </VStack>

      {/* Where the root's and its words' roots' meanings came from. */}
      <Box mt={2}>
        <FeedbackSources
          entries={sourceEntries({
            parts: [
              { origin: family.origin, type: "root", fieldSources: family.fieldSources },
              ...family.members.flatMap((m) => m.parts ?? []),
            ],
          })}
          notebookHref={
            family.key?.notebookId
              ? `/notebooks/etymology/${encodeURIComponent(family.key.notebookId)}?origin=${encodeURIComponent(family.origin)}`
              : "/learn"
          }
        />
      </Box>

      {relearn ? (
        <Text fontSize="xs" color="fg.muted" mt={3} data-testid="relearn-family-status">
          {relearnStatus(family, relearn)}
        </Text>
      ) : (
        <Box display="flex" alignItems="center" justifyContent="space-between" gap={2} mt={3} flexWrap="wrap">
          <Text fontSize="xs" color="fg.muted" data-testid={family.counted ? undefined : "root-family-companion"}>
            {excluded
              ? "Excluded — this root family won't be quizzed."
              : !family.counted
                ? "Companion — not counted."
                : family.nextReviewDate
                  ? `Next review: ${family.nextReviewDate}`
                  : "Due again next session"}
          </Text>
          <Button size="xs" variant="outline" disabled={busy} onClick={toggleExclude}>
            {busy ? <Spinner size="xs" /> : excluded ? "Resume" : "Exclude from quiz"}
          </Button>
        </Box>
      )}
      {error && (
        <Text role="alert" color="red.fg" fontSize="sm" mt={1}>
          {error}
        </Text>
      )}
    </Box>
  );
}

export default function RootFamilyFeedback({
  result,
  relearnTargets,
  relearnNotebookNames = {},
  onChange,
}: {
  result: RootFamilyRoundResult;
  relearnTargets?: RootFamilyKey[];
  relearnNotebookNames?: Record<string, string>;
  // onChange reports a change made on a card: a meaning marked or undone, a
  // family excluded or resumed.
  onChange: (update: RoundUpdate) => void;
}) {
  const targetIds = new Set((relearnTargets ?? []).map(rootFamilyKeyId));
  const targetNotebooks = new Set((relearnTargets ?? []).map((k) => k.notebookId));
  const role = (f: RootFamilyResult): RelearnFamilyRole => {
    const notebookId = f.key?.notebookId ?? "";
    if (targetIds.has(rootFamilyKeyId(f.key))) return { isTarget: true };
    if (targetNotebooks.has(notebookId)) return { isTarget: false };
    return { isTarget: false, borrowedFrom: relearnNotebookNames[notebookId] || notebookId };
  };
  return (
    <VStack align="stretch" gap={3}>
      {result.families.map((f, i) => (
        <FamilyCard
          key={rootFamilyKeyId(f.key)}
          family={f}
          flipped={result.marks?.[i]}
          excluded={result.excluded?.[i] ?? false}
          relearn={relearnTargets ? role(f) : undefined}
          onChange={(patch) => onChange((prev) => patchRound(prev, i, patch))}
        />
      ))}
      {result.lookAlikes.length > 0 && (
        <Box p={4} bg="panel" borderWidth="1px" borderColor="border" borderRadius="lg">
          <Text fontWeight="bold" mb={2}>
            Look-alikes
          </Text>
          <VStack align="stretch" gap={2}>
            {result.lookAlikes.map((la) => (
              <Box key={la.word} data-misplaced={la.placedCorrectly ? undefined : "true"}>
                <Box display="flex" alignItems="center" gap={2} flexWrap="wrap">
                  <Text fontWeight="semibold">{la.word}</Text>
                  <Mark ok={la.placedCorrectly} label="Not related" />
                </Box>
                {!la.placedCorrectly && (
                  <Text fontSize="xs" color="red.fg">
                    You put it in {placedLabel(la.placedGroup)}; it only looks like {la.looksLike}.
                  </Text>
                )}
                {la.note && (
                  <Text fontSize="sm" color="fg.muted">
                    {la.note}
                  </Text>
                )}
              </Box>
            ))}
          </VStack>
        </Box>
      )}
    </VStack>
  );
}
