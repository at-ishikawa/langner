import type { ReactNode } from "react";
import NextLink from "next/link";
import { Box, Heading, Text, VStack } from "@chakra-ui/react";

// The privacy policy: what Langner stores, who else receives it, and how to
// delete it. It is public (SessionProvider's PUBLIC_PATHS) so it can be read
// before signing up and linked from Google's sign-in consent screen. Keep it in
// step with what the app actually stores and sends.

const LAST_UPDATED = "January 2, 2027";

function Section({ title, children }: { title: string; children: ReactNode }) {
  return (
    <Box as="section">
      <Heading as="h2" size="md" mb={2}>
        {title}
      </Heading>
      <VStack align="stretch" gap={2} fontSize="sm" lineHeight="1.7">
        {children}
      </VStack>
    </Box>
  );
}

function Item({ children }: { children: ReactNode }) {
  return (
    <Text as="li" ml={5}>
      {children}
    </Text>
  );
}

export default function PrivacyPage() {
  return (
    <Box p={4} maxW="2xl" mx="auto" pb={12}>
      <Heading size="lg" mb={1}>
        Privacy policy
      </Heading>
      <Text fontSize="sm" color="fg.muted" mb={6}>
        Last updated {LAST_UPDATED}
      </Text>
      <VStack align="stretch" gap={7}>
        <Section title="What Langner stores">
          <Box as="ul">
            <Item>
              An ID from your Google account, so you can sign in, and a username Langner makes up for you. Langner
              doesn&apos;t store your email address, your name or your photo.
            </Item>
            <Item>The notebooks you upload and the words you save while reading books.</Item>
            <Item>
              Your learning history: which words you answered, when, whether you were right, and when each word is due
              again. The answers you type are kept with how they were graded, to improve the grading.
            </Item>
            <Item>Your settings, such as your review schedule.</Item>
            <Item>The API keys you add for an AI provider, stored encrypted. They are never shown again.</Item>
            <Item>
              Sign-in sessions for the website and the command-line tool. Langner uses one cookie during Google
              sign-in and one that keeps you signed in; there are no ads, analytics or tracking cookies.
            </Item>
          </Box>
        </Section>

        <Section title="Who else receives your data">
          <Box as="ul">
            <Item>Google, to sign you in.</Item>
            <Item>
              The AI provider whose key you add (OpenAI or Google Gemini). To grade an answer, Langner sends it your
              answer and what it is checked against: the word, its meaning and example sentences. Words you look up
              that aren&apos;t in the dictionary are sent too. This uses your own key, under that provider&apos;s
              terms and privacy policy.
            </Item>
            <Item>
              Supabase, which hosts the database, and Vercel, which runs the website and server. They store and
              process the data only to run Langner.
            </Item>
          </Box>
          <Text>Langner doesn&apos;t sell your data or share it with anyone else.</Text>
        </Section>

        <Section title="Published notebooks">
          <Text>
            A notebook you publish can be seen and studied by every Langner user, with its sources and license. Your
            learning history on it stays private. You can hand a notebook to another user, who must accept it, or to
            the Langner admin; the new owner can then update or delete it.
          </Text>
        </Section>

        <Section title="Deleting your data">
          <Text>
            Delete your account in <NextLink href="/settings" style={{ textDecoration: "underline" }}>Settings</NextLink>{" "}
            → Delete account. This deletes your account, your notebooks, the words you saved, your learning history,
            your API keys, your settings and your sessions, at once and for good. Notebooks you published are deleted
            too, unless other learners study them: so that they don&apos;t lose them, you must first hand those to a new
            owner. Copies in the hosting provider&apos;s database backups are removed when those backups expire.
          </Text>
          <Text>
            You can also remove an API key in Settings at any time, and delete a notebook or make it private with the langner command-line tool.
          </Text>
        </Section>

        <Section title="Questions">
          <Text>
            Ask on the project&apos;s{" "}
            <a href="https://github.com/at-ishikawa/langner/issues" style={{ textDecoration: "underline" }}>
              issue tracker
            </a>
            .
          </Text>
        </Section>
      </VStack>
    </Box>
  );
}
