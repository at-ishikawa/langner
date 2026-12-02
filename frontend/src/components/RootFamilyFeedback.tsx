"use client";

import { useState } from "react";
import { Box, Button, Spinner, Text, VStack } from "@chakra-ui/react";
import {
  quizClient,
  messageForActionError,
  type RootFamilyKey,
  type RootFamilyLookAlikeResult,
  type RootFamilyResult,
} from "@/lib/client";
import { PronounceButton } from "@/components/PronounceButton";
import { rootFamilyKeyId } from "@/lib/rootFamily";

// RootFamilyRoundResult is a graded round, from the Roots quiz or Relearn.
export interface RootFamilyRoundResult {
  families: RootFamilyResult[];
  lookAlikes: RootFamilyLookAlikeResult[];
}

// RootFamilyFeedback shows a graded round: one card per root family — the
// root, ✓/✗ for the sort and for the meaning, and EVERY word of the family with
// its meaning (study only, not graded), the misplaced ones marked with where
// they were put — then the look-alikes. Each card has its own Exclude action, a
// deliberate "stop quizzing this root family" that is separate from answering
// wrong; its state changes only after the server confirmed it.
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

function FamilyCard({ family, relearn }: { family: RootFamilyResult; relearn?: RelearnFamilyRole }) {
  const [excluded, setExcluded] = useState(false);
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState<string | null>(null);

  const toggleExclude = async () => {
    setBusy(true);
    setError(null);
    try {
      if (excluded) {
        await quizClient.resumeRootFamily({ key: family.key });
      } else {
        await quizClient.excludeRootFamily({ key: family.key });
      }
      setExcluded(!excluded);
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
        <Text fontWeight="bold" fontSize="lg" css={{ overflowWrap: "anywhere" }}>
          {family.origin}{" "}
          <Text as="span" fontSize="sm" fontWeight="normal" color="fg.muted">
            {family.language}
          </Text>
        </Text>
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
        <Text fontSize="sm" color="fg.muted" mt={1}>
          {family.note}
        </Text>
      )}

      <Box display="flex" gap={4} mt={3} flexWrap="wrap">
        <Mark ok={family.sortedCorrectly} label="Sorted" />
        <Mark ok={family.meaningCorrect} label="Meaning" />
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
              {misplaced && (
                <Text fontSize="xs" color="red.fg">
                  You put it in {placedLabel(m.placedGroup)}; it belongs to {family.origin}.
                </Text>
              )}
            </Box>
          );
        })}
      </VStack>

      {relearn ? (
        <Text fontSize="xs" color="fg.muted" mt={3} data-testid="relearn-family-status">
          {relearnStatus(family, relearn)}
        </Text>
      ) : (
        <Box display="flex" alignItems="center" justifyContent="space-between" gap={2} mt={3} flexWrap="wrap">
          <Text fontSize="xs" color="fg.muted">
            {excluded
              ? "Excluded — this root family won't be quizzed."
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
}: {
  result: RootFamilyRoundResult;
  relearnTargets?: RootFamilyKey[];
  relearnNotebookNames?: Record<string, string>;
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
      {result.families.map((f) => (
        <FamilyCard
          key={rootFamilyKeyId(f.key)}
          family={f}
          relearn={relearnTargets ? role(f) : undefined}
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
