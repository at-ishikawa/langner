"use client";

import { useCallback, useEffect, useState } from "react";
import { useRouter } from "next/navigation";
import { Box, Button, Input, Spinner, Text } from "@chakra-ui/react";
import { quizClient, messageForActionError, type RelearnCard, type RelearnRootFamilyRound } from "@/lib/client";
import { relearnCountLabel, useRelearnStore } from "@/store/relearnStore";

// The look-back window, in whole hours: the server accepts 1..MAX_WINDOW_HOURS
// (rejecting anything else with RLN-104) and uses DEFAULT_WINDOW_HOURS for 0.
export const DEFAULT_WINDOW_HOURS = 12;
export const MAX_WINDOW_HOURS = 720;
const QUICK_PICKS = [6, 12, 24, 48, 168];
// WINDOW_STORAGE_KEY remembers the learner's last window on this device.
export const WINDOW_STORAGE_KEY = "langner.relearnWindowHours";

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

  useEffect(() => {
    const saved = readSavedWindow();
    setWindowText(String(saved));
    setWindowHours(saved);
  }, []);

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

  const familyCount = rootRounds.reduce((n, r) => n + r.targets.length, 0);
  const empty = cards.length === 0 && familyCount === 0;

  const handleStart = () => {
    if (empty) return;
    seedQueue(cards, rootRounds, windowHours ?? 0);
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

      {windowInvalid ? null : loading ? (
        <Box textAlign="center" py={4} aria-live="polite">
          <Spinner size="sm" />
        </Box>
      ) : error ? (
        <Text color="red.fg" fontSize="sm" py={2} role="alert">
          {error}
        </Text>
      ) : empty ? (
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
        <Text fontSize="sm" fontWeight="medium" py={2} aria-live="polite">
          {relearnCountLabel(cards.length, familyCount)} to relearn
        </Text>
      )}
      {!windowInvalid && !loading && !error && undrillable > 0 && (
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
