"use client";

import { Box, Link as ChakraLink, Text } from "@chakra-ui/react";

// AttributionInfo is where one example or field came from: a source the
// notebook declares, already resolved by the server (link is the per-item link,
// or the source's own url). Content the author wrote has none and renders no
// attribution at all.
export interface AttributionInfo {
  name: string;
  license: string;
  link: string;
}

export interface NotebookSourceInfo {
  id: string;
  name: string;
  url: string;
  license: string;
  licenseUrl: string;
}

function MaybeLink({ href, children }: { href: string; children: React.ReactNode }) {
  if (!href) return <>{children}</>;
  return (
    <ChakraLink href={href} target="_blank" rel="noopener noreferrer" color="inherit" textDecoration="underline">
      {children}
    </ChakraLink>
  );
}

// ExampleAttribution is the small muted line under an example that came from
// a source: "— Name · License", linked to the item. Show it only where the
// example's word is revealed (never while a quiz asks for the word).
export function ExampleAttribution({ source }: { source?: AttributionInfo }) {
  if (!source) return null;
  return (
    <Text fontSize="xs" color="fg.muted" data-testid="example-attribution">
      <MaybeLink href={source.link}>
        {"— "}
        {source.name}
        {source.license && ` · ${source.license}`}
      </MaybeLink>
    </Text>
  );
}

// FieldSource is the "Source: Name" note next to a field (a meaning, an
// origin, …) that came from a source.
export function FieldSource({ source }: { source?: AttributionInfo }) {
  if (!source) return null;
  return (
    <Text as="span" display="block" fontSize="xs" color="fg.muted" data-testid="field-source">
      Source: <MaybeLink href={source.link}>{source.name}</MaybeLink>
    </Text>
  );
}

// SourcesFooter lists every source a notebook declares with its license, plus
// the notebook's own license. Renders nothing for a notebook without either.
export function SourcesFooter({
  license,
  licenseUrl,
  sources,
}: {
  license: string;
  licenseUrl: string;
  sources: NotebookSourceInfo[];
}) {
  if (!license && !licenseUrl && sources.length === 0) return null;
  return (
    <Box as="footer" mt={6} pt={3} borderTopWidth="1px" borderColor="border" fontSize="xs" color="fg.muted" data-testid="sources-footer">
      {(license || licenseUrl) && (
        <Text mb={sources.length > 0 ? 2 : 0} data-testid="notebook-license">
          This notebook is licensed under <MaybeLink href={licenseUrl}>{license || licenseUrl}</MaybeLink>.
        </Text>
      )}
      {sources.length > 0 && (
        <>
          <Text fontWeight="semibold">Sources</Text>
          <Box as="ul" pl={4} listStyleType="disc">
            {sources.map((s, i) => (
              <li key={`${s.id}-${i}`}>
                <MaybeLink href={s.url}>{s.name}</MaybeLink>
                {s.license && (
                  <>
                    {" · "}
                    <MaybeLink href={s.licenseUrl}>{s.license}</MaybeLink>
                  </>
                )}
              </li>
            ))}
          </Box>
        </>
      )}
    </Box>
  );
}
