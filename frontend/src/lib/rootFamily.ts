import type { RootFamilyKey } from "@/lib/client";

// rootFamilyKeyId is the string a root family is compared by on the client.
// Every key comes from the server's catalog, so the fields are compared as is.
export function rootFamilyKeyId(k: RootFamilyKey | undefined): string {
  return `${k?.notebookId}|${k?.origin}|${k?.language}|${k?.sense}`;
}
