"use client";

import { useState, type MouseEvent } from "react";
import { Box, IconButton, Spinner, Text, type IconButtonProps } from "@chakra-ui/react";
import { quizClient, messageForActionError } from "@/lib/client";

// audioUrls caches each root's audio (as a Blob URL) for the rest of the
// session, so tapping a root again plays it without another request.
const audioUrls = new Map<string, string>();

// cacheKey mirrors the server's key normalization (language trimmed and
// lower-cased, text trimmed and NFC), so "Latin" and "latin" share an entry.
function cacheKey(language: string, text: string): string {
  return `${language.trim().toLowerCase()}|${text.trim().normalize("NFC")}`;
}

const fetchFailed = "Couldn't play this pronunciation. Check your connection and try again.";
// PRN-107 is raised here, never by the server: the audio arrived but the
// browser couldn't play it.
const playbackFailed = "Couldn't play this pronunciation. Your browser couldn't play the audio. (Error PRN-107)";

/** isSpokenPart reports whether an origin part gets a 🔊: roots (and untyped
 * parts, which are roots in practice), not prefixes or suffixes — a bare
 * affix like "de" or "-ion" isn't a word to pronounce. */
export function isSpokenPart(type?: string): boolean {
  const t = (type ?? "").trim().toLowerCase();
  return t !== "prefix" && t !== "suffix";
}

type PlayState = "idle" | "loading" | "playing" | "played" | "error";

interface RootPronounceButtonProps {
  /** The root, e.g. "facere". */
  text: string;
  /** The root's language as the notebook names it, e.g. "Latin". */
  language?: string;
  size?: IconButtonProps["size"];
}

// RootPronounceButton plays the AI-generated pronunciation of an etymology root
// in its own language (restored classical Latin, reconstructed Ancient Greek,
// …). The server generates it on the first play anywhere — with the learner's
// own API key — and serves the stored audio to everyone afterwards. A failure
// is never silent: the coded message shows next to the button.
//
// Unlike PronounceButton it reads nothing from `window` while rendering (Audio
// and Blob URLs are touched only on click), so the server and client render
// the same button and there is no hydration trap. Only render it where the
// root is already shown — a root is never the hidden answer of a quiz.
export function RootPronounceButton({ text, language = "", size = "xs" }: RootPronounceButtonProps) {
  const [state, setState] = useState<PlayState>("idle");
  const [error, setError] = useState<string | null>(null);
  const lang = language.trim();

  const play = async (e: MouseEvent) => {
    // The button may sit inside a clickable card or a link (the etymology
    // browse pages); a tap plays the root, it doesn't open the card.
    e.stopPropagation();
    e.preventDefault();
    setError(null);
    const key = cacheKey(lang, text);
    let url = audioUrls.get(key);
    if (!url) {
      setState("loading");
      try {
        const res = await quizClient.getPronunciation({ language: lang, text });
        url = URL.createObjectURL(new Blob([res.audio as BlobPart], { type: res.mimeType }));
        audioUrls.set(key, url);
      } catch (err) {
        setState("error");
        setError(messageForActionError(err, fetchFailed));
        return;
      }
    }
    const audio = new Audio(url);
    audio.onplaying = () => setState("playing");
    audio.onended = () => setState("played");
    try {
      await audio.play();
    } catch {
      setState("error");
      setError(playbackFailed);
    }
  };

  return (
    <Box as="span" display="inline-flex" alignItems="center" gap={1} flexWrap="wrap" minW={0}>
      <IconButton
        aria-label={`Play ${lang ? `${lang} ` : ""}pronunciation of ${text}`}
        title="Play pronunciation"
        size={size}
        variant="ghost"
        color="fg.muted"
        flexShrink={0}
        data-testid="root-pronounce"
        data-state={state}
        disabled={state === "loading"}
        onMouseDown={(e) => e.preventDefault()}
        onClick={play}
      >
        {state === "loading" ? <Spinner size="xs" /> : "🔊"}
      </IconButton>
      {error && (
        <Text as="span" role="alert" fontSize="xs" color="red.fg" css={{ overflowWrap: "anywhere" }}>
          {error}
        </Text>
      )}
    </Box>
  );
}
