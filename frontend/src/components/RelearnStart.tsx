"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Box, Button, Checkbox, Input, Spinner, Text, VStack } from "@chakra-ui/react";
import {
  quizClient,
  messageForActionError,
  QuizType,
  type RelearnCard,
  type RelearnRootFamilyRound,
} from "@/lib/client";
import { relearnCountLabel, useRelearnStore } from "@/store/relearnStore";
import { MEANING_TO_WORD, WORD_TO_MEANING, WORD_TO_SENTENCE } from "@/lib/quizTypeLabels";

// The look-back window, in whole hours: the server accepts 1..MAX_WINDOW_HOURS
// (rejecting anything else with RLN-104) and uses DEFAULT_WINDOW_HOURS for 0.
export const DEFAULT_WINDOW_HOURS = 12;
export const MAX_WINDOW_HOURS = 720;
const QUICK_PICKS = [6, 12, 24, 48, 168];
// WINDOW_STORAGE_KEY remembers the learner's last window on this device.
export const WINDOW_STORAGE_KEY = "langner.relearnWindowHours";

// A Relearn session can be narrowed to the quiz types the misses came from,
// like the Notebook words parts. A missed word is Reverse, Sentence or Grammar
// when it was missed there, else Standard (recognition); Roots are the root
// families missed in the Roots quiz.
export type RelearnPart = "standard" | "reverse" | "sentence" | "grammar" | "roots";
const relearnParts: { key: RelearnPart; title: string }[] = [
  { key: "standard", title: WORD_TO_MEANING },
  { key: "reverse", title: MEANING_TO_WORD },
  { key: "sentence", title: WORD_TO_SENTENCE },
  { key: "grammar", title: "Grammar" },
  { key: "roots", title: "Roots" },
];
const ALL_PARTS: Record<RelearnPart, boolean> = { standard: true, reverse: true, sentence: true, grammar: true, roots: true };
// PARTS_STORAGE_KEY remembers the learner's last choice on this device.
export const PARTS_STORAGE_KEY = "langner.relearnParts";

// cardPart is the quiz type a missed word is relearned under.
export function cardPart(card: RelearnCard): RelearnPart {
  if (card.sourceQuizType === QuizType.REVERSE) return "reverse";
  if (card.sourceQuizType === QuizType.GRAMMAR) return "grammar";
  if (card.sourceQuizType === QuizType.SENTENCE) return "sentence";
  return "standard";
}

function readSavedParts(): Record<RelearnPart, boolean> {
  try {
    const saved = JSON.parse(window.localStorage.getItem(PARTS_STORAGE_KEY) ?? "null");
    if (saved && typeof saved === "object") {
      return Object.fromEntries(relearnParts.map(({ key }) => [key, saved[key] !== false])) as Record<RelearnPart, boolean>;
    }
  } catch {
    // Unreadable: every part.
  }
  return ALL_PARTS;
}

function saveParts(parts: Record<RelearnPart, boolean>) {
  try {
    window.localStorage.setItem(PARTS_STORAGE_KEY, JSON.stringify(parts));
  } catch {
    // Remembering the choice is a convenience; without storage it resets.
  }
}

// parseWindowHours is the typed window as whole hours, or null when it isn't
// one the server accepts.
function parseWindowHours(text: string): number | null {
  if (!/^\d+$/.test(text.trim())) return null;
  const n = Number(text.trim());
  return n >= 1 && n <= MAX_WINDOW_HOURS ? n : null;
}

// readSavedWindow is the remembered window, or the default when there is
// none or storage is unavailable.
function readSavedWindow(): number {
  try {
    return parseWindowHours(window.localStorage.getItem(WINDOW_STORAGE_KEY) ?? "") ?? DEFAULT_WINDOW_HOURS;
  } catch {
    return DEFAULT_WINDOW_HOURS;
  }
}

function saveWindow(hours: number) {
  try {
    window.localStorage.setItem(WINDOW_STORAGE_KEY, String(hours));
  } catch {
    // Remembering the window is a convenience; without storage it resets.
  }
}

// RelearnStart is the Relearn tab's content: choose a look-back window, see
// how much is pooled, and start. It renders inline under the Quiz hub's tab
// row (no page chrome of its own), so the Relearn tab behaves like the
// Vocabulary / Etymology tabs. The pool holds the missed words and the root
// families missed in the Roots quiz (as Roots rounds); both are counted.
//
// The window is typed as any whole number of hours (quick-pick chips fill
// it). A typed value is applied on blur or Enter, so typing doesn't call the
// server per keystroke; an invalid value shows an inline message and calls
// nothing. The applied value is remembered in localStorage.
export default function RelearnStart() {
  const router = useRouter();
  // windowHours is the applied window (null until the remembered one is read
  // after mount, so server and first client render agree).
  const [windowHours, setWindowHours] = useState<number | null>(null);
  const [windowText, setWindowText] = useState(String(DEFAULT_WINDOW_HOURS));
  const [windowInvalid, setWindowInvalid] = useState(false);
  const [cards, setCards] = useState<RelearnCard[]>([]);
  const [rootRounds, setRootRounds] = useState<RelearnRootFamilyRound[]>([]);
  const [undrillable, setUndrillable] = useState(0);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState<string | null>(null);
  const seedQueue = useRelearnStore((s) => s.seedQueue);
  // parts are the quiz types the session covers (all by default; read after
  // mount like the window).
  const [parts, setParts] = useState<Record<RelearnPart, boolean>>(ALL_PARTS);

  useEffect(() => {
    const saved = readSavedWindow();
    setWindowText(String(saved));
    setWindowHours(saved);
    setParts(readSavedParts());
  }, []);

  const togglePart = (part: RelearnPart) => {
    setParts((prev) => {
      const next = { ...prev, [part]: !prev[part] };
      saveParts(next);
      return next;
    });
  };

  const loadPool = useCallback(async (hours: number) => {
    setLoading(true);
    setError(null);
    try {
      const res = await quizClient.startRelearnQuiz({ windowHours: hours });
      setCards(res.cards ?? []);
      setRootRounds(res.rootFamilyRounds ?? []);
      setUndrillable(res.undrillableRootFamilies ?? 0);
    } catch (err) {
      setError(messageForActionError(err, "Failed to load the relearn pool. Please try again."));
      setCards([]);
      setRootRounds([]);
      setUndrillable(0);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    if (windowHours !== null) void loadPool(windowHours);
  }, [windowHours, loadPool]);

  // applyWindow applies a typed or picked window: a valid one is remembered
  // and (when it changed) reloads the pool; an invalid one only shows the
  // inline message.
  const applyWindow = (text: string) => {
    setWindowText(text);
    const hours = parseWindowHours(text);
    setWindowInvalid(hours === null);
    if (hours === null) return;
    saveWindow(hours);
    setWindowHours(hours);
  };

  // What each part holds, and what the ticked parts start.
  const partCount: Record<RelearnPart, number> = {
    standard: cards.filter((c) => cardPart(c) === "standard").length,
    reverse: cards.filter((c) => cardPart(c) === "reverse").length,
    sentence: cards.filter((c) => cardPart(c) === "sentence").length,
    grammar: cards.filter((c) => cardPart(c) === "grammar").length,
    roots: rootRounds.reduce((n, r) => n + r.targets.length, 0),
  };
  const pickedCards = cards.filter((c) => parts[cardPart(c)]);
  const pickedRounds = parts.roots ? rootRounds : [];
  const familyCount = parts.roots ? partCount.roots : 0;
  const nothingMissed = cards.length === 0 && partCount.roots === 0;
  const empty = pickedCards.length === 0 && familyCount === 0;
  const anyPart = relearnParts.some(({ key }) => parts[key]);

  const handleStart = () => {
    if (empty) return;
    // The ticked quiz types are mixed, not run one block after another.
    seedQueue(pickedCards, pickedRounds, windowHours ?? 0, Math.random);
    router.push("/quiz/relearn/session");
  };

  return (
    <Box p={4}>
      <Text fontSize="sm" color="fg.muted" mb={4}>
        Re-drill the words you recently got wrong. Nothing here is saved to your history or schedule.
      </Text>

      <Box as="label" display="flex" alignItems="center" gap={2} flexWrap="wrap" fontSize="sm" fontWeight="semibold">
        Look back over the last
        <Input
          type="number"
          inputMode="numeric"
          min={1}
          max={MAX_WINDOW_HOURS}
          step={1}
          w="5.5rem"
          size="sm"
          value={windowText}
          aria-invalid={windowInvalid}
          aria-describedby="relearn-window-help"
          onChange={(e) => setWindowText(e.target.value)}
          onBlur={(e) => applyWindow(e.target.value)}
          onKeyDown={(e) => {
            if (e.key === "Enter") applyWindow(e.currentTarget.value);
          }}
        />
        hours
      </Box>
      <Box display="flex" gap={2} flexWrap="wrap" mt={2} mb={1} role="group" aria-label="Quick picks">
        {QUICK_PICKS.map((n) => {
          const active = !windowInvalid && windowHours === n;
          return (
            <Box
              as="button"
              key={n}
              onClick={() => applyWindow(String(n))}
              px={3}
              py={1}
              borderRadius="full"
              borderWidth="1px"
              fontSize="xs"
              fontFamily="mono"
              cursor="pointer"
              bg={active ? "brand.solid" : "transparent"}
              color={active ? "brand.contrast" : "fg.muted"}
              borderColor={active ? "brand.solid" : "border"}
              css={{ fontVariantNumeric: "tabular-nums" }}
              aria-pressed={active}
            >
              {n}h
            </Box>
          );
        })}
      </Box>
      <Text id="relearn-window-help" fontSize="xs" color={windowInvalid ? "red.fg" : "fg.muted"} mb={4}>
        {windowInvalid
          ? `Enter a whole number of hours from 1 to ${MAX_WINDOW_HOURS}.`
          : `Any whole number of hours up to ${MAX_WINDOW_HOURS} (30 days). Default: ${DEFAULT_WINDOW_HOURS}.`}
      </Text>

      {/* The quiz types are always shown, so they can be picked before (or
          without) anything to relearn; their counts appear once loaded. */}
      <VStack align="stretch" gap={2} py={2} role="group" aria-label="Quiz types to relearn">
        {relearnParts.map(({ key, title }) => (
          <Checkbox.Root key={key} checked={parts[key]} onCheckedChange={() => togglePart(key)}>
            <Checkbox.HiddenInput />
            <Checkbox.Control />
            <Checkbox.Label>
              {title}
              {!loading && !error && !windowInvalid && (
                <Text as="span" fontSize="xs" color="fg.muted" fontWeight="normal">
                  {" "}({key === "roots" ? relearnCountLabel(0, partCount[key]) : relearnCountLabel(partCount[key], 0)})
                </Text>
              )}
            </Checkbox.Label>
          </Checkbox.Root>
        ))}
      </VStack>

      {windowInvalid ? null : loading ? (
        <Box textAlign="center" py={4} aria-live="polite">
          <Spinner size="sm" />
        </Box>
      ) : error ? (
        <Text color="red.fg" fontSize="sm" py={2} role="alert">
          {error}
        </Text>
      ) : nothingMissed ? (
        <Box textAlign="center" py={4}>
          <Text fontSize="2xl">🎉</Text>
          <Text fontSize="sm" fontWeight="medium" mt={1}>
            Nothing to relearn.
          </Text>
          <Text fontSize="xs" color="fg.muted">
            You&apos;re all caught up for this window. Try widening it above.
          </Text>
        </Box>
      ) : (
        <Text fontSize="sm" fontWeight="medium" py={2} aria-live="polite" color={anyPart && !empty ? undefined : "red.fg"}>
          {!anyPart
            ? "Pick at least one quiz type."
            : empty
              ? "Nothing to relearn in the ticked quiz types."
              : `${relearnCountLabel(pickedCards.length, familyCount)} to relearn`}
        </Text>
      )}
      {!windowInvalid && !loading && !error && parts.roots && undrillable > 0 && (
        <Text fontSize="xs" color="fg.muted" role="status">
          {undrillable} missed root {undrillable === 1 ? "family" : "families"} can&apos;t be re-drilled here: there is
          no other root family or look-alike to sort it against.
        </Text>
      )}

      <Button
        colorPalette="brand"
        w="full"
        mt={2}
        onClick={handleStart}
        disabled={loading || empty || windowInvalid}
      >
        Start
      </Button>
    </Box>
  );
}
