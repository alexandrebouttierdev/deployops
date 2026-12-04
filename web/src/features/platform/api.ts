import { useQuery } from "@tanstack/react-query";
import { z } from "zod";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

const platformSchema = z.object({
  exposure: z.enum(["direct", "cloudflare-tunnel"]),
});
export type Platform = z.infer<typeof platformSchema>;

/** How the installation receives public traffic (ADR-016). */
export function usePlatform() {
  return useQuery({
    queryKey: ["platform"],
    queryFn: async ({ signal }) =>
      parseResponse(
        platformSchema,
        await request(apiUrl("/platform"), { signal }),
      ),
    staleTime: Infinity,
  });
}
