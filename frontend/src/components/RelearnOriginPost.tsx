"use client";

import { useEffect, useMemo, useRef, useState } from "react";
import { Box, Button, Input, Spinner, Text } from "@chakra-ui/react";
import {
  quizClient,
  QuizType,
  type RelearnCard,
  type SubmitRelearnAnswerResponse,
} from "@/lib/client";
import { OriginBreakdown } from "@/components/OriginBreakdown";
import { PronounceButton } from "@/components/PronounceButton";
import { RootPronounceButton } from "@/components/RootPronounceButton";
import { YourAnswer } from "@/components/YourAnswer";
import RelearnContext from "@/components/RelearnContext";
import { responseTimeSince } from "@/lib/responseTime";
import { ExampleAttribution } from "@/components/Attribution";

// RelearnOriginPost presents ONE etymology origin the way the etymology family
// card does: the origin (with its meaning) heads the screen, and every missed
// word that shares that origin is listed with an inline box to recall it. A
// family can MIX directions — each word is drilled in the direction it was
// missed (originDirection):
//
//   - recognition (STANDARD / unset) → show the WORD, type its MEANING.
//   - reverse (REVERSE)              → show the MEANING (+ masked contexts),
//                                       type the WORD.
//
// Each word grades individually through SubmitRelearnAnswer keyed by its own
// note_id — the backend picks the matching grader from the card's direction, so
// a reverse word is graded produce-the-word (not the meaning grader). Grouping
// is purely presentation, so the per-word grading path (and relearn's
// write-nothing guarantee) is unchanged.
//
// Relearn re-drills missed words and persists NOTHING (see
// .claude/rules/quiz-ui-invariants). There is no skip / "Don't know" and no
// Exclude control here — a word is one of two states:
//
//   - unanswered  → on "See answers" it is graded INCORRECT (a normal miss).
//                   SubmitRelearnAnswer persists nothing, so the word stays
//                   "misunderstood" and therefore DUE.
//   - answered    → correct / incorrect from the grader.
//
// On "Next", onComplete reports the words answered WRONG (unanswered→incorrect
// included) so the caller can re-queue just those as a smaller family screen and
// re-drill them this session until they are answered correctly — mirroring the
// single-card re-drill at the group level. Excluding a word from future quizzes
// is done only in the normal quizzes; a Relearn miss never writes any state.

interface GradedWord {
  answer: string;
  res: SubmitRelearnAnswerResponse;
}

export interface RelearnOriginPostProps {
  originText: string;
  originMeaning: string;
  type: string;
  language: string;
  englishForms: string[];
  words: RelearnCard[];
  // relatedWords are the OTHER words from this origin (word + short meaning),
  // shown as display-only reference AFTER the card is answered. The backend
  // already excludes the drilled words and any excluded sibling. Default [].
  relatedWords?: RelearnCard["relatedWords"];
  // onComplete fires on "Next" with the words answered WRONG this pass
  // (unanswered→incorrect included) and how many were correct. The caller
  // re-queues the wrong words so they are re-drilled this session.
  onComplete: (wrongWords: RelearnCard[], correctCount: number) => void;
}

export function RelearnOriginPost({
  originText,
  originMeaning,
  type,
  language,
  englishForms,
  words,
  relatedWords = [],
  onComplete,
}: RelearnOriginPostProps) {
  const [inputs, setInputs] = useState<Record<string, string>>({});
  const [results, setResults] = useState<Record<string, GradedWord>>({});
  const [grading, setGrading] = useState<string[]>([]);
  const [selectedKey, setSelectedKey] = useState<string | null>(null);
  const [error, setError] = useState<string | null>(null);
  // overrides holds a per-word in-session verdict that overrides the grader's
  // (a key present means overridden; the value is the learner's verdict). It is
  // LOCAL state only — Relearn persists nothing (quiz-ui-invariants U1). Flipping
  // a ✓ word to ✗ makes onComplete re-queue it so it re-drills THIS session
  // (completeOrigin); flipping a ✗ word to ✓ drops it. No RPC, no skipped_at.
  const [overrides, setOverrides] = useState<Record<string, boolean>>({});
  const inputRefs = useRef<Map<string, HTMLInputElement>>(new Map());
  const rowRefs = useRef<Map<string, HTMLElement>>(new Map());
  const focusTimeRef = useRef<Map<string, number>>(new Map());

  const orderedKeys = useMemo(() => words.map((w) => w.noteId.toString()), [words]);
  const wordByKey = useMemo(() => {
    const m = new Map<string, RelearnCard>();
    for (const w of words) m.set(w.noteId.toString(), w);
    return m;
  }, [words]);

  const originBadge = [type, language].filter(Boolean).join(" · ");

  const isDone = (key: string) => key in results || grading.includes(key);
  const nextUnansweredAfter = (afterIndex: number): string | null => {
    for (let i = afterIndex + 1; i < orderedKeys.length; i++) {
      if (!isDone(orderedKeys[i])) return orderedKeys[i];
    }
    for (let i = 0; i <= afterIndex; i++) {
      if (!isDone(orderedKeys[i])) return orderedKeys[i];
    }
    return null;
  };

  // effectiveCorrect is the verdict shown/counted for a word: the learner's
  // override when set, otherwise the grader's result. undefined for an
  // un-graded word.
  const effectiveCorrect = (key: string): boolean | undefined =>
    key in overrides ? overrides[key] : results[key]?.res.correct;

  const toggleOverride = (key: string) =>
    setOverrides((o) => ({ ...o, [key]: !results[key]?.res.correct }));
  const undoOverride = (key: string) =>
    setOverrides((o) => {
      const next = { ...o };
      delete next[key];
      return next;
    });

  const gradedCount = orderedKeys.filter((k) => k in results).length;
  const correctCount = orderedKeys.filter((k) => effectiveCorrect(k) === true).length;
  const remainingCount = orderedKeys.filter((k) => !isDone(k)).length;
  const selected = selectedKey ? results[selectedKey] : undefined;
  const selectedWord = selectedKey ? wordByKey.get(selectedKey) : undefined;
  const selectedReverse = selectedWord?.originDirection === QuizType.REVERSE;
  const selectedCorrect = selectedKey ? effectiveCorrect(selectedKey) === true : false;
  const selectedOverridden = selectedKey ? selectedKey in overrides : false;

  // Keep the selected row scrolled into view alongside the pinned feedback sheet,
  // so the word and its meaning/why are visible together — never buried below the
  // Next button on a long family.
  useEffect(() => {
    if (selectedKey) {
      rowRefs.current.get(selectedKey)?.scrollIntoView?.({ block: "center", behavior: "smooth" });
    }
  }, [selectedKey]);

  // grade one word. An empty value is the "unanswered → incorrect" case (the
  // backend grades an empty answer wrong). reveal opens the feedback sheet
  // automatically when the result is not correct.
  const grade = async (word: RelearnCard, value: string, reveal: boolean) => {
    const key = word.noteId.toString();
    const startedAt = focusTimeRef.current.get(key);
    const responseTimeMs = startedAt !== undefined ? responseTimeSince(startedAt) : BigInt(0);
    setGrading((g) => (g.includes(key) ? g : [...g, key]));
    try {
      const res = await quizClient.submitRelearnAnswer({
        noteId: word.noteId,
        answer: value,
        isSkipped: false,
        responseTimeMs,
      });
      setResults((r) => ({ ...r, [key]: { answer: value, res } }));
      setError(null);
      if (reveal && !res.correct) setSelectedKey(key);
    } catch {
      setError("A word couldn't be graded. Re-type it to retry.");
    } finally {
      setGrading((g) => g.filter((k) => k !== key));
    }
  };

  // Grade one word the moment its box is committed (Enter / blur), and jump the
  // cursor to the next unanswered box.
  const commitWord = (word: RelearnCard, indexInOrder: number) => {
    const key = word.noteId.toString();
    const value = (inputs[key] ?? "").trim();
    if (!value || isDone(key)) return;
    const nextKey = nextUnansweredAfter(indexInOrder);
    if (nextKey) setTimeout(() => inputRefs.current.get(nextKey)?.focus(), 0);
    void grade(word, value, true);
  };

  // Reveal any still-empty words by grading them INCORRECT (a normal miss —
  // never skipped), then open the first not-correct word.
  const revealAnswers = async () => {
    const remaining = words.filter((w) => !isDone(w.noteId.toString()));
    await Promise.all(remaining.map((w) => grade(w, "", false)));
    const firstToShow =
      orderedKeys.find((k) => results[k] && !results[k].res.correct) ??
      remaining[0]?.noteId.toString() ??
      orderedKeys[0];
    if (firstToShow) setSelectedKey(firstToShow);
  };

  const setInput = (key: string, value: string) =>
    setInputs((prev) => ({ ...prev, [key]: value }));

  return (
    <Box pb={{ base: selected ? 80 : 0, md: 0 }} maxW="100%">
      <Box display="flex" justifyContent="space-between" mb={2}>
        <Text fontSize="xs" color="brand.fg" fontWeight="medium">
          Etymology — recall each word
        </Text>
        <Text fontSize="xs" color="fg.muted" aria-live="polite">
          {correctCount} / {orderedKeys.length} correct
          {grading.length > 0 ? " · grading…" : ""}
        </Text>
      </Box>

      {/* Origin header — the shared root, its meaning, and the family below it. */}
      <Box
        p={4}
        bg="panel"
        borderWidth="1px"
        borderColor="border"
        borderRadius="lg"
        mb={4}
        maxW="100%"
        data-testid="relearn-origin-post"
      >
        <OriginHeader
          originText={originText}
          originLanguage={language}
          originBadge={originBadge}
          originMeaning={originMeaning}
          englishForms={englishForms}
        />

        <Box display="flex" flexDirection="column" gap={2} mt={3}>
          {words.map((word, indexInOrder) => {
            const key = word.noteId.toString();
            const graded = results[key];
            const isGrading = grading.includes(key);

            if (graded) {
              const isSel = key === selectedKey;
              // Reflect the learner's in-session override on the chip too.
              const chipCorrect = effectiveCorrect(key) === true;
              const c = chipCorrect
                ? { bg: "green.subtle", color: "green.fg", glyph: "✓" }
                : { bg: "red.subtle", color: "red.fg", glyph: "✗" };
              return (
                <Box
                  key={key}
                  ref={(el: HTMLElement | null) => {
                    if (el) rowRefs.current.set(key, el);
                    else rowRefs.current.delete(key);
                  }}
                  role="button"
                  tabIndex={0}
                  aria-pressed={isSel}
                  aria-label={`${word.entry} — ${chipCorrect ? "correct" : "incorrect"}`}
                  onClick={() => setSelectedKey(key)}
                  onKeyDown={(e) => {
                    if (e.key === "Enter" || e.key === " ") {
                      e.preventDefault();
                      setSelectedKey(key);
                    }
                  }}
                  cursor="pointer"
                  display="inline-flex"
                  alignItems="baseline"
                  gap={2}
                  px={2}
                  py={1}
                  borderRadius="md"
                  bg={c.bg}
                  color={c.color}
                  outlineWidth={isSel ? "2px" : undefined}
                  outlineStyle={isSel ? "solid" : undefined}
                  outlineColor="brand.solid"
                  maxW="100%"
                  overflowWrap="anywhere"
                >
                  <Text as="span" fontWeight="bold" aria-hidden="true">{c.glyph}</Text>
                  <Text as="span" fontWeight="medium">{word.entry}</Text>
                </Box>
              );
            }

            if (isGrading) {
              return (
                <Box key={key} display="inline-flex" alignItems="baseline" gap={2}>
                  <Text as="span" fontWeight="bold" color="brand.fg">
                    {word.entry}
                  </Text>
                  <Spinner size="xs" />
                </Box>
              );
            }

            const reverse = word.originDirection === QuizType.REVERSE;
            const input = (
              <Input
                ref={(el: HTMLInputElement | null) => {
                  if (el) inputRefs.current.set(key, el);
                  else inputRefs.current.delete(key);
                }}
                size="sm"
                display="inline-block"
                w="auto"
                minW="8rem"
                maxW="100%"
                aria-label={reverse ? `Word for "${word.meaning}"` : `Meaning for "${word.entry}"`}
                placeholder={reverse ? "the word" : "meaning"}
                value={inputs[key] ?? ""}
                onFocus={() => focusTimeRef.current.set(key, Date.now())}
                onChange={(e) => setInput(key, e.target.value)}
                onKeyDown={(e) => {
                  if (e.key === "Enter") {
                    e.preventDefault();
                    commitWord(word, indexInOrder);
                  }
                }}
                onBlur={() => commitWord(word, indexInOrder)}
              />
            );

            // Reverse: show the MEANING (and masked contexts) as the prompt and
            // ask for the word. Recognition: show the WORD and ask its meaning.
            if (reverse) {
              return (
                <Box key={key} display="flex" flexDirection="column" gap={1} maxW="100%">
                  <Text fontWeight="semibold" color="fg" overflowWrap="anywhere">
                    {word.meaning}
                  </Text>
                  {/* Only masked hints: the raw context contains the answer. */}
                  {word.contexts
                    .filter((c) => c.maskedContext)
                    .map((c, i) => (
                      <Text key={i} fontSize="sm" color="fg.muted" overflowWrap="anywhere">
                        {c.maskedContext}
                      </Text>
                    ))}
                  {input}
                </Box>
              );
            }

            return (
              <Box key={key} display="flex" flexDirection="column" gap={1} maxW="100%">
                <Box display="inline-flex" flexWrap="wrap" alignItems="center" gap={2} maxW="100%">
                  <Text as="span" fontWeight="bold" color="brand.fg" overflowWrap="anywhere">
                    {word.entry}
                  </Text>
                  {/* Recognition shows the word as the prompt, so hearing it is
                      safe (reverse words hide it — the branch above). */}
                  <PronounceButton text={word.entry} />
                  {input}
                </Box>
                {/* Full example as usage context while asking — the same hint the
                    single-card recognition screen shows. Reverse words mask the
                    word instead (the contexts branch above); recognition shows it
                    in full because the WORD, not the answer, is on screen. */}
                {word.examples.map((ex, i) => (
                  <Text key={i} fontSize="sm" color="fg.muted" overflowWrap="anywhere">
                    {ex.speaker ? `${ex.speaker}: ` : ""}
                    {ex.text}
                  </Text>
                ))}
              </Box>
            );
          })}
        </Box>
      </Box>

      {/* Per-word feedback. Inline (static) on desktop so it sits directly
          under the card it explains; a viewport-fixed bottom sheet on phones
          (where the card is short) so it never buries the controls. */}
      {selected && selectedWord && (
        <Box
          // Phone (base): a viewport-fixed bottom sheet so a short card never
          // buries it. Desktop (md+): static/inline, flowing right under the
          // card above the Continue button — no fixed sheet, no pb reserve, no
          // top-chip-to-bottom-sheet gap. Single node (CSS-only), SSR-safe.
          position={{ base: "fixed", md: "static" }}
          bottom={{ base: 0, md: "auto" }}
          left={{ base: 0, md: "auto" }}
          right={{ base: 0, md: "auto" }}
          mx="auto"
          mt={{ base: 0, md: 2 }}
          maxH={{ base: "60vh", md: "none" }}
          overflowY={{ base: "auto", md: "visible" }}
          overflowX="hidden"
          bg="bg.subtle"
          borderWidth="1px"
          borderColor="border"
          borderRadius="lg"
          p={3}
          boxShadow={{ base: "0 -4px 12px rgba(0,0,0,0.12)", md: "none" }}
          data-testid="relearn-origin-feedback"
        >
          <Box display="flex" alignItems="center" justifyContent="space-between" mb={2}>
            <Text
              fontSize="xs"
              fontWeight="bold"
              color={selectedCorrect ? "green.fg" : "red.fg"}
            >
              {selectedCorrect ? "✓ Correct" : "✗ Incorrect"}
              {selectedOverridden && (
                <Text as="span" fontWeight="normal" fontStyle="italic"> (overridden)</Text>
              )}
            </Text>
            <Button size="xs" variant="ghost" onClick={() => setSelectedKey(null)} aria-label="Close details">
              ✕
            </Button>
          </Box>

          {/* In-session Mark-as-Correct/Incorrect override — LOCAL only, mirrors
              the single-card Relearn screen. Flipping a ✓ word to ✗ re-drills it
              this session; flipping ✗ to ✓ drops it. Persists nothing (no RPC, no
              skipped_at). See .claude/rules/quiz-ui-invariants.md. */}
          {selectedKey && (
            selectedOverridden ? (
              <Button
                size="xs"
                variant="outline"
                colorPalette="gray"
                mb={2}
                onClick={() => undoOverride(selectedKey)}
                data-testid="relearn-origin-override-undo"
              >
                Undo override
              </Button>
            ) : (
              <Button
                size="xs"
                variant="outline"
                colorPalette={selectedCorrect ? "red" : "brand"}
                mb={2}
                onClick={() => toggleOverride(selectedKey)}
                data-testid="relearn-origin-override"
              >
                {selectedCorrect ? "Mark as incorrect" : "Mark as correct"}
              </Button>
            )
          )}

          {/* The vocabulary feedback order of every quiz (see QuizResultCard):
              the expected answer, in bold — the word for a reverse word, the
              meaning otherwise — then the other side, then what the learner
              typed. */}
          {selectedReverse ? (
            <>
              {/* The word is revealed in this review panel (opened after answering),
                  so pronouncing it leaks nothing. */}
              <Box display="flex" alignItems="center" gap={2}>
                <Text fontWeight="bold">{selectedWord.entry}</Text>
                {selected.res.wordDetail?.pronunciation && (
                  <Text fontSize="sm" color="fg.muted" fontFamily="mono">/{selected.res.wordDetail.pronunciation}/</Text>
                )}
                <PronounceButton text={selectedWord.entry} />
              </Box>
              <Text fontSize="sm" mb={1}>
                <Text as="span" fontWeight="semibold">Meaning: </Text>
                <Text as="span" data-testid="relearn-answer">
                  {(selected.res.meaning || selectedWord.meaning).trim() || <Text as="span" color="fg.muted">(no meaning in the notebook)</Text>}
                </Text>
              </Text>
            </>
          ) : (
            <>
              <Text fontSize="sm" mb={1}>
                <Text as="span" fontWeight="semibold">Meaning: </Text>
                <Text as="span" fontWeight="bold" data-testid="relearn-answer">
                  {(selected.res.meaning || selectedWord.meaning).trim() || <Text as="span" color="fg.muted">(no meaning in the notebook)</Text>}
                </Text>
              </Text>
              {/* The word is revealed in this review panel (opened after answering),
                  so pronouncing it leaks nothing. */}
              <Box display="flex" alignItems="center" gap={2}>
                <Text>{selectedWord.entry}</Text>
                {selected.res.wordDetail?.pronunciation && (
                  <Text fontSize="sm" color="fg.muted" fontFamily="mono">/{selected.res.wordDetail.pronunciation}/</Text>
                )}
                <PronounceButton text={selectedWord.entry} />
              </Box>
            </>
          )}
          <Box mb={1}>
            <YourAnswer answer={selected.answer} />
          </Box>
          {selected.res.reason && (
            <Text fontSize="sm" fontStyle="italic" color="fg.muted" mt={1}>
              {selected.res.reason}
            </Text>
          )}
          {/* Where the word's examples came from, now that it is answered: the
              recognition prompt showed them without attribution. A reverse word
              carries none (its ref could be the answer); examples without a
              source keep the sheet as it was. */}
          {!selectedReverse && selectedWord.examples.some((ex) => ex.source) && (
            <Box mt={2} data-testid="origin-example-sources">
              {selectedWord.examples.map((ex, i) => (
                <Box key={i}>
                  <Text fontSize="sm" color="fg.muted" overflowWrap="anywhere">
                    {ex.speaker ? `${ex.speaker}: ` : ""}
                    {ex.text}
                  </Text>
                  <ExampleAttribution source={ex.source} />
                </Box>
              ))}
            </Box>
          )}
          {selected.res.wordDetail?.originParts && selected.res.wordDetail.originParts.length > 0 && (
            <Box mt={2}>
              <Text fontSize="xs" color="fg.muted" mb={1}>Origin</Text>
              <OriginBreakdown
                parts={selected.res.wordDetail.originParts.map((p) => ({
                  origin: p.origin,
                  meaning: p.meaning,
                  language: p.language,
                  type: p.type,
                  fieldSources: p.fieldSources,
                }))}
              />
            </Box>
          )}
          {selected.res.literal && (
            <Text fontSize="xs" color="fg.muted" fontStyle="italic" mt={1}>
              {selected.res.literal}
            </Text>
          )}
          {/* Where-it-appears example scenes for the graded word, mirroring the
              single-card Relearn screen. RelearnContext returns null on empty
              scenes, so a word without examples renders nothing extra. */}
          <RelearnContext
            entry={selectedWord.entry}
            scenes={selected.res.contextScenes ?? []}
            exampleWords={[]}
          />
        </Box>
      )}

      {/* Related words from this origin — display-only reference (word + short
          meaning), shown ONLY after every word is answered (remainingCount === 0),
          never during the question state (so it can't hint a reverse answer). The
          backend already excludes the drilled words and any excluded sibling. */}
      {remainingCount === 0 && relatedWords.length > 0 && (
        <Box
          mb={3}
          p={3}
          bg="bg.subtle"
          borderWidth="1px"
          borderColor="border"
          borderRadius="lg"
          maxW="100%"
          data-testid="relearn-origin-related"
        >
          <Text fontSize="xs" fontWeight="medium" color="fg.muted" mb={2}>
            Related words from this origin
          </Text>
          <Box display="flex" flexDirection="column" gap={1}>
            {relatedWords.map((m) => (
              <Box key={m.word} display="flex" alignItems="center" gap={1} maxW="100%">
                <Text fontSize="sm" overflowWrap="anywhere">
                  <Text as="span" fontWeight="semibold">{m.word}</Text>
                  {m.meaning ? (
                    <Text as="span" color="fg.muted"> — {m.meaning}</Text>
                  ) : null}
                </Text>
                {/* Reference words are revealed (shown only after the card is
                    answered), so pronouncing them leaks nothing. */}
                <PronounceButton text={m.word} size="2xs" />
              </Box>
            ))}
          </Box>
        </Box>
      )}

      {remainingCount > 0 ? (
        <Button
          colorPalette="brand"
          w="full"
          size="lg"
          // Both action buttons must be unclickable while any word is grading: a
          // word committed just before "See answers" is still in flight, and
          // advancing would grade the rest empty and open feedback mid-grade,
          // racing the committed answer. (revealAnswers already skips grading
          // words via isDone, so even a stray tap can't re-grade one empty.)
          disabled={grading.length > 0}
          onClick={() => void revealAnswers()}
        >
          {grading.length > 0 ? "Grading…" : `See answers (${remainingCount} left)`}
        </Button>
      ) : (
        <Button
          colorPalette="brand"
          w="full"
          size="lg"
          // A word committed just before Next is still grading; leaving Next
          // enabled lets the learner advance past it and discard the in-flight
          // grade (the reported bug). Disable Next until every grade has landed.
          disabled={grading.length > 0}
          onClick={() =>
            onComplete(
              // Words the learner ends this pass on as NOT correct re-drill this
              // session — honouring an in-session override (a ✓ flipped to ✗
              // re-queues; a ✗ flipped to ✓ drops).
              words.filter((w) => effectiveCorrect(w.noteId.toString()) !== true),
              correctCount,
            )
          }
          data-testid="relearn-origin-next"
        >
          {grading.length > 0 ? "Grading…" : "Continue"}
        </Button>
      )}
      {error && (
        <Text fontSize="xs" color="red.fg" mt={1} textAlign="center" role="alert">
          {error}
        </Text>
      )}

      <Box mt={2} minH="1rem" textAlign="center">
        {remainingCount === 0 && gradedCount > 0 && (
          <Text fontSize="xs" color="fg.muted">
            Tap any word above to review it.
          </Text>
        )}
      </Box>
    </Box>
  );
}

// OriginHeader renders the origin header: the source-language root, an optional
// type/language badge, the origin's English gloss, and — when present — its
// English combining-form spellings as small chips (study context for learning
// the derived vocabulary; e.g. the Latin root "liber" → lib, liv).
//
// The origin is shown from the start (it is the card's subject, never the
// hidden answer, in recognition and reverse alike), so its 🔊 is too.
function OriginHeader({
  originText,
  originLanguage,
  originBadge,
  originMeaning,
  englishForms,
}: {
  originText: string;
  originLanguage: string;
  originBadge: string;
  originMeaning: string;
  englishForms: string[];
}) {
  return (
    <Box>
      <Box display="flex" alignItems="center" gap={1} flexWrap="wrap" minW={0}>
        <Text fontSize="lg" fontWeight="bold" overflowWrap="anywhere">{originText}</Text>
        <RootPronounceButton text={originText} language={originLanguage} />
      </Box>
      {originBadge && (
        <Text fontSize="xs" color="fg.muted">{originBadge}</Text>
      )}
      {originMeaning && (
        <Text fontSize="sm" color="fg">{originMeaning}</Text>
      )}
      {englishForms.length > 0 && (
        <Box display="flex" flexWrap="wrap" gap={1} mt={2} data-testid="relearn-origin-english-forms">
          {englishForms.map((form) => (
            <Text
              key={form}
              as="span"
              fontSize="xs"
              fontWeight="medium"
              px={2}
              py={0.5}
              borderRadius="md"
              bg="brand.subtle"
              color="brand.fg"
              overflowWrap="anywhere"
            >
              {form}
            </Text>
          ))}
        </Box>
      )}
    </Box>
  );
}
