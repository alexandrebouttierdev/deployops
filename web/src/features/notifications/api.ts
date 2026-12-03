import { useMutation, useQuery, useQueryClient } from "@tanstack/react-query";
import { z } from "zod";
import { apiUrl, parseResponse, request } from "@/lib/api/client";

export const channelKindSchema = z.enum([
  "gotify",
  "telegram",
  "email",
  "webhook",
]);
export type ChannelKind = z.infer<typeof channelKindSchema>;

export const KIND_LABELS: Record<ChannelKind, string> = {
  gotify: "Gotify",
  telegram: "Telegram",
  email: "E-mail",
  webhook: "Webhook HTTP",
};

export const eventSchema = z.enum([
  "deployment.succeeded",
  "deployment.failed",
  "deployment.blocked",
  "certificate.expiring",
  "certificate.failed",
  "task.failed",
]);
export type NotificationEvent = z.infer<typeof eventSchema>;

export const EVENT_LABELS: Record<NotificationEvent, string> = {
  "deployment.succeeded": "Déploiement réussi",
  "deployment.failed": "Déploiement échoué",
  "deployment.blocked": "Déploiement bloqué par le Security Gate",
  "certificate.expiring": "Certificat expirant dans 14 jours",
  "certificate.failed": "Certificat en échec",
  "task.failed": "Tâche planifiée en échec",
};

const settingsSchema = z.object({
  url: z.string().optional(),
  chat_id: z.string().optional(),
  recipients: z.array(z.string()).optional(),
});
export type ChannelSettings = z.infer<typeof settingsSchema>;

const channelSchema = z.object({
  id: z.uuid(),
  kind: channelKindSchema,
  name: z.string(),
  settings: settingsSchema,
  events: z.array(eventSchema),
  enabled: z.boolean(),
  has_secret: z.boolean(),
  last_status: z.enum(["", "ok", "failed"]),
  last_error: z.string(),
  last_sent_at: z.string().nullable(),
  created_at: z.string(),
  updated_at: z.string(),
});
export type Channel = z.infer<typeof channelSchema>;

const listSchema = z.object({
  items: z.array(channelSchema),
  email_enabled: z.boolean(),
  events: z.array(eventSchema),
});

const deliverySchema = z.object({
  id: z.uuid(),
  event: z.string(),
  title: z.string(),
  status: z.enum(["pending", "sent", "failed", "skipped"]),
  attempts: z.number().int(),
  last_error: z.string(),
  occurred_at: z.string(),
  created_at: z.string(),
  sent_at: z.string().nullable(),
});
export type Delivery = z.infer<typeof deliverySchema>;

export const notificationKeys = {
  all: ["notification-channels"] as const,
  deliveries: (id: string) =>
    ["notification-channels", id, "deliveries"] as const,
};

/** A channel definition; an empty secret keeps the stored one. */
export interface ChannelInput {
  kind?: ChannelKind;
  name: string;
  settings: ChannelSettings;
  events: NotificationEvent[];
  enabled?: boolean;
  secret?: string;
}

export function useNotificationChannels() {
  return useQuery({
    queryKey: notificationKeys.all,
    queryFn: async ({ signal }) =>
      parseResponse(
        listSchema,
        await request(apiUrl("/notification-channels"), { signal }),
      ),
  });
}

export function useChannelDeliveries(id: string, enabled: boolean) {
  return useQuery({
    queryKey: notificationKeys.deliveries(id),
    enabled,
    queryFn: async ({ signal }) =>
      parseResponse(
        z.object({ items: z.array(deliverySchema) }),
        await request(
          apiUrl(`/notification-channels/${id}/deliveries?limit=10`),
          { signal },
        ),
      ).items,
  });
}

function useChannelMutation<T>(fn: (input: T) => Promise<unknown>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () =>
      queryClient.invalidateQueries({ queryKey: notificationKeys.all }),
  });
}

function useChannelCommand<R>(fn: () => Promise<R>) {
  const queryClient = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: () =>
      queryClient.invalidateQueries({ queryKey: notificationKeys.all }),
  });
}

export function useCreateChannel() {
  return useChannelMutation(async (input: ChannelInput) =>
    parseResponse(
      channelSchema,
      await request(apiUrl("/notification-channels"), {
        method: "POST",
        body: input,
      }),
    ),
  );
}

export function useUpdateChannel(id: string) {
  return useChannelMutation(async (input: ChannelInput) =>
    parseResponse(
      channelSchema,
      await request(apiUrl(`/notification-channels/${id}`), {
        method: "PATCH",
        body: input,
      }),
    ),
  );
}

export function useTestChannel(id: string) {
  return useChannelCommand(async () =>
    parseResponse(
      channelSchema,
      await request(apiUrl(`/notification-channels/${id}/test`), {
        method: "POST",
      }),
    ),
  );
}

export function useDeleteChannel(id: string) {
  return useChannelCommand(async () => {
    await request(apiUrl(`/notification-channels/${id}`), { method: "DELETE" });
  });
}
