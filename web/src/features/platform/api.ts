import { useQuery } from "@tanstack/react-query";
import { z } from "zod";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

const platformSchema = z.object({
  exposure: z.enum(["lan", "direct", "cloudflare-tunnel"]),
});
export type Platform = z.infer<typeof platformSchema>;
export type Exposure = Platform["exposure"];

/**
 * How the installation receives traffic: local network only (ADR-017),
 * directly from Internet, or through Cloudflare Tunnel (ADR-016).
 */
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
