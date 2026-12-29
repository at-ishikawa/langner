"use client";

import { useState } from "react";
import NextLink from "next/link";
import { Box, Button, Link as ChakraLink, Text } from "@chakra-ui/react";
import type { AttributionInfo } from "./Attribution";

// SourceEntry is one sourced piece of a feedback card: what it is ("Meaning",
// "Example 1", "Root glorbare") and where it came from.
export interface SourceEntry {
  label: string;
  source: AttributionInfo;
}

const FIELD_LABELS: [field: string, label: string][] = [
  ["meaning", "Meaning"],
  ["definition", "Definition"],
  ["origin", "Origin"],
  ["pronunciation", "Pronunciation"],
  ["synonyms", "Synonyms"],
  ["antonyms", "Antonyms"],
  ["note", "Note"],
];

type FieldSources = { [field: string]: AttributionInfo | undefined } | undefined;

interface SourcedPart {
  origin: string;
  type?: string;
  fieldSources?: FieldSources;
}

function partLabel(p: SourcedPart): string {
  const kind = p.type ? p.type.charAt(0).toUpperCase() + p.type.slice(1) : "Root";
  return `${kind} ${p.origin}`;
}

// sourceEntries lists what on a feedback card came from a source, in the order
// the card shows it: the word's fields, its examples, then its roots. Content
// without a source is the author's own and is left out.
export function sourceEntries({
  fieldSources,
  examples,
  parts,
}: {
  fieldSources?: FieldSources;
  examples?: (AttributionInfo | undefined)[];
  parts?: SourcedPart[];
}): SourceEntry[] {
  const out: SourceEntry[] = [];
  const add = (label: string, source?: AttributionInfo) => {
    if (!source) return;
    if (out.some((e) => e.label === label && e.source.link === source.link && e.source.name === source.name)) return;
    out.push({ label, source });
  };
  for (const [field, label] of FIELD_LABELS) add(label, fieldSources?.[field]);
  (examples ?? []).forEach((src, i) => add(`Example ${i + 1}`, src));
  for (const p of parts ?? []) {
    add(partLabel(p), p.fieldSources?.["meaning"]);
    add(`${partLabel(p)} note`, p.fieldSources?.["note"]);
  }
  return out;
}

// notebookPageHref is the page holding a word's licenses: its notebook page,
// anchored to the word.
export function notebookPageHref(notebookId: string, word?: string): string {
  const base = `/notebooks/${encodeURIComponent(notebookId)}`;
  return word ? `${base}?word=${encodeURIComponent(word)}` : base;
}

// FeedbackSources is the one "Sources" control of a quiz feedback card: a small
// muted toggle, collapsed by default, that lists where the card's sourced
// content came from (each name linked to the item) and ends with a link to the
// notebook page, which holds the licenses. No license text is shown here. A
// card with nothing sourced renders nothing.
export function FeedbackSources({ entries, notebookHref }: { entries: SourceEntry[]; notebookHref: string }) {
  const [open, setOpen] = useState(false);
  if (entries.length === 0) return null;
  return (
    <Box data-testid="feedback-sources" fontSize="xs" color="fg.muted">
      <Button
        size="xs"
        variant="ghost"
        color="fg.muted"
        px={1}
        onClick={() => setOpen(!open)}
        aria-expanded={open}
      >
        Sources {open ? "▴" : "▾"}
      </Button>
      {open && (
        <Box as="ul" pl={2} mt={1} listStyleType="none" data-testid="feedback-sources-list">
          {entries.map((e, i) => (
            <li key={i}>
              <Text as="span">{e.label} — </Text>
              {e.source.link ? (
                <ChakraLink href={e.source.link} target="_blank" rel="noopener noreferrer" color="inherit" textDecoration="underline">
                  {e.source.name} ↗
                </ChakraLink>
              ) : (
                <Text as="span">{e.source.name}</Text>
              )}
            </li>
          ))}
          <li>
            <ChakraLink asChild color="inherit" textDecoration="underline">
              <NextLink href={notebookHref}>Licenses: see the notebook ›</NextLink>
            </ChakraLink>
          </li>
        </Box>
      )}
    </Box>
  );
}
