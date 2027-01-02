"use client";

import { Suspense } from "react";
import { useSearchParams } from "next/navigation";
import NextLink from "next/link";
import { Box, Button, Heading, Text, VStack } from "@chakra-ui/react";
import { login } from "@/lib/auth";

const errorMessages: Record<string, string> = {
  invalid_state: "Your sign-in session expired. Please try again.",
  exchange_failed: "Sign-in with Google failed. Please try again.",
  userinfo_failed: "Could not read your Google profile. Please try again.",
  missing_code: "Sign-in with Google was interrupted. Please try again.",
  server_error: "Something went wrong. Please try again.",
};

function LoginContent() {
  const searchParams = useSearchParams();
  const error = searchParams.get("error");
  const message = error ? (errorMessages[error] ?? errorMessages.server_error) : null;
  const deleted = searchParams.get("deleted") === "1";

  return (
    <Box
      minH="100vh"
      display="flex"
      alignItems="center"
      justifyContent="center"
      px={4}
    >
      <VStack gap={6} maxW="sm" textAlign="center">
        <Heading size="lg">Langner</Heading>
        <Text color="fg.muted">
          Sign in with Google to continue. New here? Your account is created
          automatically — there is no separate sign-up.
        </Text>
        {deleted && (
          <Box role="status" w="100%" bg="green.subtle" color="green.fg" borderRadius="md" px={4} py={3} fontSize="sm">
            Your account and its data were deleted.
          </Box>
        )}
        {message && (
          <Box
            role="alert"
            w="100%"
            borderWidth="1px"
            borderColor="red.emphasized"
            bg="red.subtle"
            color="red.fg"
            borderRadius="md"
            px={4}
            py={3}
            fontSize="sm"
          >
            {message}
          </Box>
        )}
        <Button colorPalette="brand" onClick={() => login()} w="100%">
          Sign in with Google
        </Button>
        <Text fontSize="xs" color="fg.muted">
          Read how Langner uses your data in the{" "}
          <NextLink href="/privacy" style={{ textDecoration: "underline" }}>
            privacy policy
          </NextLink>
          .
        </Text>
      </VStack>
    </Box>
  );
}

export default function LoginPage() {
  return (
    <Suspense fallback={null}>
      <LoginContent />
    </Suspense>
  );
}
