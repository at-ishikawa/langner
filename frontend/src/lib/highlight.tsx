import React from "react";
import { Text } from "@chakra-ui/react";

// escapeRegex escapes a literal string for safe use inside a RegExp.
function escapeRegex(value: string): string {
  return value.replace(/[.*+?^${}()|[\]\\]/g, "\\$&");
}

// boldSpan renders one bolded piece of an example sentence.
function boldSpan(text: string, key: React.Key): React.ReactNode {
  return (
    <Text as="span" key={key} fontWeight="bold" color="brand.fg">
      {text}
    </Text>
  );
}

// splitBold bolds every match of re in text. Every part of a match must sit in
// a capture group; the groups listed in boldGroups (1-based) are bolded and the
// rest — the words filling a placeholder, the spaces between words — are kept
// plain. matched reports whether the regex hit anything (so callers can fall
// through to the next rule).
function splitBold(
  text: string,
  re: RegExp,
  boldGroups: Set<number> = new Set([1]),
): { nodes: React.ReactNode[]; matched: boolean } {
  const nodes: React.ReactNode[] = [];
  let last = 0;
  let key = 0;
  for (const m of text.matchAll(re)) {
    const start = m.index ?? 0;
    if (start > last) nodes.push(<React.Fragment key={key++}>{text.slice(last, start)}</React.Fragment>);
    for (let g = 1; g < m.length; g++) {
      const part = m[g] ?? "";
      if (!part) continue;
      nodes.push(boldGroups.has(g) ? boldSpan(part, key++) : <React.Fragment key={key++}>{part}</React.Fragment>);
    }
    last = start + m[0].length;
  }
  if (last === 0) return { nodes: [text], matched: false };
  if (last < text.length) nodes.push(<React.Fragment key={key++}>{text.slice(last)}</React.Fragment>);
  return { nodes, matched: true };
}

// The placeholders an idiom's headword uses, and what fills them in a
// sentence. They mirror the backend's reverse matcher
// (backend/internal/quiz/reverse_match.go).
const WORD = "[\\p{L}\\p{N}'’-]+";
const OBJECT_PLACEHOLDERS = new Set(["someone", "somebody", "something", "sb", "sth"]);
const POSSESSIVE_PLACEHOLDERS = new Set(["one's", "someone's", "somebody's"]);
const POSSESSIVE_FILL = `(?:my|your|his|her|its|our|their|(?:${WORD}\\s+){0,2}${WORD}['’]s)`;
const REFLEXIVE_FILL =
  "(?:myself|yourself|himself|herself|itself|ourselves|yourselves|themselves)";
// An object placeholder stands for one to four words ("the owners", "him").
const OBJECT_FILL = `(?:${WORD}(?:\\s+${WORD}){0,3}?)`;

const isVowel = (c: string) => "aeiou".includes(c);

// regularInflections returns the regular -s / -es / -ed / -d / -ing forms of a
// word, as the backend's regularInflections does (irregular forms like
// "lost" are not derived; an author adds a highlight for those).
export function regularInflections(w: string): string[] {
  const n = w.length;
  if (n === 0) return [];
  const last = w[n - 1];
  const consonantY = last === "y" && n > 1 && !isVowel(w[n - 2]);
  const out: string[] = [];
  if (/(s|x|z|ch|sh)$/.test(w)) out.push(w + "es");
  else if (last === "o") out.push(w + "s", w + "es");
  else if (consonantY) out.push(w.slice(0, -1) + "ies");
  else out.push(w + "s");
  if (last === "e") out.push(w + "d");
  else if (consonantY) out.push(w.slice(0, -1) + "ied");
  else out.push(w + "ed");
  out.push(last === "e" && !w.endsWith("ee") ? w.slice(0, -1) + "ing" : w + "ing");
  if (n >= 3 && !isVowel(last) && !"wxy".includes(last) && isVowel(w[n - 2]) && !isVowel(w[n - 3])) {
    out.push(w + last + "ed", w + last + "ing");
  }
  return out;
}

// idiomPattern builds a regex for a multi-word headword as it appears in a
// sentence: placeholders ("someone", "one's", "oneself") match the words that
// fill them, and each other word may take a regular inflection. Only the
// headword's own words are bold groups. Returns null for a single word (those
// stay exact: lemma "high" must never bold "highs" or "highway").
function idiomPattern(lemma: string): { re: RegExp; boldGroups: Set<number> } | null {
  const tokens = lemma
    .toLowerCase()
    .replace(/[‘’ʼ]/g, "'")
    .replace(/[()]/g, "")
    .split(/\s+/)
    .filter(Boolean);
  if (tokens.length < 2) return null;
  const groups: string[] = [];
  const boldGroups = new Set<number>();
  tokens.forEach((t, i) => {
    if (i > 0) groups.push("(\\s+)");
    if (OBJECT_PLACEHOLDERS.has(t)) groups.push(`(${OBJECT_FILL})`);
    else if (POSSESSIVE_PLACEHOLDERS.has(t)) groups.push(`(${POSSESSIVE_FILL})`);
    else if (t === "oneself") groups.push(`(${REFLEXIVE_FILL})`);
    else {
      const forms = [t, ...regularInflections(t)].map((f) => escapeRegex(f).replace(/'/g, "['’]"));
      groups.push(`(${forms.join("|")})`);
      boldGroups.add(groups.length);
    }
  });
  const re = new RegExp(`(?<![\\p{L}\\p{N}])${groups.join("")}(?![\\p{L}\\p{N}])`, "giu");
  return { re, boldGroups };
}

// highlightExpression bolds the target word inside an example sentence.
//
// Matching is case-insensitive and whole-word; precedence (first rule that
// matches wins):
//  1. highlight — bold that exact word/phrase as a WHOLE word
//     (`\bHIGHLIGHT\b`, multi-word phrases allowed). Use this for irregular or
//     inflected forms the lemma can't match exactly (e.g. lemma "go",
//     highlight "went"; lemma "obliterate", highlight "obliterated").
//  2. each lemma candidate as a WHOLE word (`\bLEMMA\b`), so lemma "high" bolds
//     "high" but never "highlight"/"highway". Both the entry and its Definition
//     alt-form are tried.
//
//  3. a multi-word lemma as an idiom (idiomPattern): placeholders match the
//     words filling them and each other word may take a regular inflection,
//     so "kick someone out" bolds "kicked" and "out" in "They kicked the
//     noisy guests out." Only the headword's own words are bolded.
//
// There is no prefix (`\bLEMMA\w*`) or substring guessing for a single word,
// and no irregular forms: if no rule matches, nothing is bolded (the author is
// expected to add a `highlight` for forms the lemma can't match).
//
// lemmas is the ordered list of lemma candidates (typically [entry,
// originalEntry]); empty/blank entries are ignored.
export function highlightExpression(
  text: string,
  lemmas: string[],
  highlight?: string,
): React.ReactNode[] {
  const trimmedHighlight = highlight?.trim();
  if (trimmedHighlight) {
    const re = new RegExp(`(\\b${escapeRegex(trimmedHighlight)}\\b)`, "gi");
    const { nodes, matched } = splitBold(text, re);
    if (matched) {
      return nodes;
    }
  }

  const candidates = lemmas
    .map((lemma) => lemma?.trim())
    .filter((lemma): lemma is string => !!lemma);

  for (const lemma of candidates) {
    const re = new RegExp(`(\\b${escapeRegex(lemma)}\\b)`, "gi");
    const { nodes, matched } = splitBold(text, re);
    if (matched) {
      return nodes;
    }
  }

  for (const lemma of candidates) {
    const idiom = idiomPattern(lemma);
    if (!idiom) continue;
    const { nodes, matched } = splitBold(text, idiom.re, idiom.boldGroups);
    if (matched) {
      return nodes;
    }
  }

  return [text];
}
