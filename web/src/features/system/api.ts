import { useQuery } from "@tanstack/react-query";
import { z } from "zod";
import { parseResponse, probeUrl, request } from "@/lib/api/client";

const readinessSchema = z.object({
  status: z.enum(["ready", "not_ready"]),
  checks: z.array(z.object({ name: z.string(), status: z.enum(["up", "down"]) })),
});

export type Readiness = z.infer<typeof readinessSchema>;

/** Reads /ready. A 503 is a valid answer describing unavailable dependencies. */
export async function fetchReadiness(signal?: AbortSignal): Promise<Readiness> {
  const data = await request(probeUrl("/ready"), { acceptStatuses: [503], ...(signal ? { signal } : {}) });
  return parseResponse(readinessSchema, data);
}

export const readinessQueryKey = ["system", "readiness"] as const;

export function useReadiness() {
  return useQuery({
    queryKey: readinessQueryKey,
    queryFn: ({ signal }) => fetchReadiness(signal),
    refetchInterval: 30_000,
    retry: false,
  });
}
