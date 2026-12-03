import { zodResolver } from "@hookform/resolvers/zod";
import { useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { z } from "zod";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Badge } from "@/components/ui/badge";
import { Button } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import { applyServerErrors, errorMessage } from "@/lib/api/form-errors";
import { formatDateTime } from "@/lib/format";
import {
  EVENT_LABELS,
  KIND_LABELS,
  channelKindSchema,
  eventSchema,
  useChannelDeliveries,
  useCreateChannel,
  useDeleteChannel,
  useNotificationChannels,
  useTestChannel,
  useUpdateChannel,
  type Channel,
  type ChannelInput,
  type ChannelKind,
  type Delivery,
} from "./api";

/**
 * Notification channels (§16, ADR-013): administrators choose where
 * deployment, certificate and scheduled task events are sent. Secrets are
 * write-only.
 */
export function NotificationsPanel() {
  const { data, isPending, error } = useNotificationChannels();
  const [adding, setAdding] = useState(false);
  return (
    <Panel title="Notifications">
      <div className="space-y-4">
        <p className="text-sm text-muted">
          Prévenez votre équipe des déploiements, des certificats et des tâches
          planifiées. L'envoi est asynchrone : une panne d'un canal ne retarde
          aucun déploiement. Jetons et secrets sont chiffrés et ne sont plus
          jamais affichés.
        </p>
        {isPending ? (
          <p role="status" className="text-muted">
            Chargement des canaux…
          </p>
        ) : error ? (
          <Alert>{errorMessage(error)}</Alert>
        ) : (
          <>
            {data.items.length === 0 ? (
              <p className="text-muted">Aucun canal de notification.</p>
            ) : (
              <ul className="divide-y divide-line">
                {data.items.map((c) => (
                  <ChannelItem
                    key={c.id}
                    channel={c}
                    emailEnabled={data.email_enabled}
                  />
                ))}
              </ul>
            )}
            {adding ? (
              <ChannelForm
                emailEnabled={data.email_enabled}
                onDone={() => {
                  setAdding(false);
                }}
              />
            ) : (
              <Button
                size="sm"
                variant="secondary"
                onClick={() => {
                  setAdding(true);
                }}
              >
                Ajouter un canal
              </Button>
            )}
          </>
        )}
      </div>
    </Panel>
  );
}

function destination(c: Channel): string {
  switch (c.kind) {
    case "telegram":
      return `Conversation ${c.settings.chat_id ?? ""}`;
    case "email":
      return (c.settings.recipients ?? []).join(", ");
    default:
      return c.settings.url ?? "";
  }
}

function ChannelItem({
  channel: c,
  emailEnabled,
}: {
  channel: Channel;
  emailEnabled: boolean;
}) {
  const test = useTestChannel(c.id);
  const remove = useDeleteChannel(c.id);
  const [editing, setEditing] = useState(false);
  const [history, setHistory] = useState(false);
  const tested = test.data;
  return (
    <li className="space-y-2 py-3">
      <div className="flex flex-wrap items-start justify-between gap-3">
        <div className="min-w-0">
          <p className="font-medium">{c.name}</p>
          <p className="break-all text-sm text-muted">
            {KIND_LABELS[c.kind]} · {destination(c)}
          </p>
          <p className="text-sm text-muted">
            {c.events.map((e) => EVENT_LABELS[e]).join(" · ")}
          </p>
          {c.last_sent_at && (
            <p className="text-sm text-muted">
              Dernier envoi le {formatDateTime(c.last_sent_at)}
              {c.last_status === "failed" && c.last_error && (
                <span className="text-fault"> : {c.last_error}</span>
              )}
            </p>
          )}
        </div>
        <div className="flex flex-wrap gap-2">
          {!c.enabled && <Badge tone="neutral">Désactivé</Badge>}
          {c.last_status === "ok" && (
            <Badge tone="ok">Dernier envoi réussi</Badge>
          )}
          {c.last_status === "failed" && (
            <Badge tone="fault">Dernier envoi en échec</Badge>
          )}
        </div>
      </div>
      {tested &&
        (tested.last_status === "ok" ? (
          <Alert tone="ok">Notification de test envoyée.</Alert>
        ) : (
          <Alert>Échec de l'envoi de test : {tested.last_error}</Alert>
        ))}
      {test.isError && <Alert>{errorMessage(test.error)}</Alert>}
      {remove.isError && <Alert>{errorMessage(remove.error)}</Alert>}
      <div className="flex flex-wrap gap-2">
        <Button
          size="sm"
          variant="secondary"
          disabled={test.isPending}
          onClick={() => {
            test.mutate();
          }}
        >
          {test.isPending ? "Envoi…" : "Envoyer un test"}
        </Button>
        <Button
          size="sm"
          variant="ghost"
          aria-expanded={editing}
          onClick={() => {
            setEditing(!editing);
          }}
        >
          Modifier
        </Button>
        <Button
          size="sm"
          variant="ghost"
          aria-expanded={history}
          onClick={() => {
            setHistory(!history);
          }}
        >
          Historique
        </Button>
        <Button
          size="sm"
          variant="ghost"
          className="text-fault"
          aria-label={`Supprimer ${c.name}`}
          disabled={remove.isPending}
          onClick={() => {
            if (
              window.confirm(`Supprimer le canal ${c.name} et son historique ?`)
            )
              remove.mutate();
          }}
        >
          Supprimer
        </Button>
      </div>
      {editing && (
        <ChannelForm
          channel={c}
          emailEnabled={emailEnabled}
          onDone={() => {
            setEditing(false);
          }}
        />
      )}
      {history && <DeliveryHistory channel={c} />}
    </li>
  );
}

const DELIVERY_STATUS: Record<
  Delivery["status"],
  { label: string; tone: "ok" | "fault" | "neutral" | "warn" }
> = {
  pending: { label: "En attente", tone: "warn" },
  sent: { label: "Envoyée", tone: "ok" },
  failed: { label: "Échec", tone: "fault" },
  skipped: { label: "Ignorée", tone: "neutral" },
};

function DeliveryHistory({ channel }: { channel: Channel }) {
  const { data, isPending, error } = useChannelDeliveries(channel.id, true);
  if (isPending) {
    return (
      <p role="status" className="text-sm text-muted">
        Chargement de l'historique…
      </p>
    );
  }
  if (error) return <Alert>{errorMessage(error)}</Alert>;
  if (data.length === 0)
    return (
      <p className="text-sm text-muted">
        Aucune notification envoyée par ce canal.
      </p>
    );
  return (
    <ul
      className="space-y-1 rounded-control bg-paper p-3 text-sm"
      aria-label={`Historique de ${channel.name}`}
    >
      {data.map((d) => {
        const st = DELIVERY_STATUS[d.status];
        return (
          <li key={d.id} className="flex flex-wrap items-center gap-2">
            <Badge tone={st.tone}>{st.label}</Badge>
            <span>{d.title}</span>
            <span className="text-muted">
              {formatDateTime(d.created_at)} · {d.attempts} tentative
              {d.attempts > 1 ? "s" : ""}
            </span>
            {d.last_error && <span className="text-fault">{d.last_error}</span>}
          </li>
        );
      })}
    </ul>
  );
}

const SECRET_LABELS: Record<ChannelKind, string | null> = {
  gotify: "Jeton d'application Gotify",
  telegram: "Jeton du bot Telegram",
  email: null,
  webhook: "Secret de signature (16 caractères au moins)",
};

function formSchema(editing: Channel | undefined) {
  return z
    .object({
      kind: channelKindSchema,
      name: z
        .string()
        .trim()
        .min(1, "Donnez un nom.")
        .max(100, "100 caractères au plus."),
      url: z.string().trim(),
      chat_id: z.string().trim(),
      recipients: z.string().trim(),
      secret: z.string().trim(),
      events: z.array(eventSchema).min(1, "Choisissez au moins un événement."),
      enabled: z.boolean(),
    })
    .superRefine((v, ctx) => {
      if (
        (v.kind === "gotify" || v.kind === "webhook") &&
        !/^https?:\/\/[^\s]+$/.test(v.url)
      ) {
        ctx.addIssue({
          code: "custom",
          path: ["url"],
          message: "URL HTTPS attendue.",
        });
      }
      if (
        v.kind === "telegram" &&
        !/^(-?\d{1,20}|@\w{5,32})$/.test(v.chat_id)
      ) {
        ctx.addIssue({
          code: "custom",
          path: ["chat_id"],
          message: "Identifiant numérique de conversation ou @nom_du_canal.",
        });
      }
      if (v.kind === "email" && splitRecipients(v.recipients).length === 0) {
        ctx.addIssue({
          code: "custom",
          path: ["recipients"],
          message: "Au moins un destinataire.",
        });
      }
      const keepsSecret =
        editing?.has_secret === true && editing.kind === v.kind;
      if (v.kind !== "email" && v.secret === "" && !keepsSecret) {
        ctx.addIssue({ code: "custom", path: ["secret"], message: "Requis." });
      }
      if (v.kind === "webhook" && v.secret !== "" && v.secret.length < 16) {
        ctx.addIssue({
          code: "custom",
          path: ["secret"],
          message: "16 caractères au moins.",
        });
      }
    });
}
type FormValues = z.infer<ReturnType<typeof formSchema>>;

function splitRecipients(raw: string): string[] {
  return raw
    .split(/[\s,;]+/)
    .map((r) => r.trim())
    .filter((r) => r !== "");
}

function toInput(v: FormValues, editing: boolean): ChannelInput {
  const settings =
    v.kind === "telegram"
      ? { chat_id: v.chat_id }
      : v.kind === "email"
        ? { recipients: splitRecipients(v.recipients) }
        : { url: v.url };
  return {
    ...(editing ? {} : { kind: v.kind }),
    name: v.name,
    settings,
    events: v.events,
    enabled: v.enabled,
    ...(v.secret !== "" ? { secret: v.secret } : {}),
  };
}

function ChannelForm({
  channel,
  emailEnabled,
  onDone,
}: {
  channel?: Channel;
  emailEnabled: boolean;
  onDone: () => void;
}) {
  const create = useCreateChannel();
  const update = useUpdateChannel(channel?.id ?? "");
  const [formError, setFormError] = useState<string | null>(null);
  const {
    register,
    handleSubmit,
    setError,
    control,
    formState: { errors, isSubmitting },
  } = useForm<FormValues>({
    resolver: zodResolver(formSchema(channel)),
    defaultValues: {
      kind: channel?.kind ?? "webhook",
      name: channel?.name ?? "",
      url: channel?.settings.url ?? "",
      chat_id: channel?.settings.chat_id ?? "",
      recipients: (channel?.settings.recipients ?? []).join(", "),
      secret: "",
      events: channel?.events ?? [
        "deployment.failed",
        "deployment.blocked",
        "certificate.failed",
        "task.failed",
      ],
      enabled: channel?.enabled ?? true,
    },
  });
  const kind = useWatch({ control, name: "kind" });
  const secretLabel = SECRET_LABELS[kind];

  const submit = handleSubmit(async (values) => {
    setFormError(null);
    try {
      if (channel) await update.mutateAsync(toInput(values, true));
      else await create.mutateAsync(toInput(values, false));
      onDone();
    } catch (error) {
      setFormError(
        applyServerErrors(error, setError, {
          kind: "kind",
          name: "name",
          "settings.url": "url",
          "settings.chat_id": "chat_id",
          "settings.recipients": "recipients",
          secret: "secret",
          events: "events",
        }),
      );
    }
  });

  return (
    <form
      noValidate
      onSubmit={(e) => void submit(e)}
      className="space-y-3 rounded-control bg-paper p-3"
    >
      <p className="font-medium">
        {channel ? `Modifier ${channel.name}` : "Nouveau canal"}
      </p>
      {formError && <Alert>{formError}</Alert>}
      <div className="grid gap-3 sm:grid-cols-2">
        <Field label="Type" error={errors.kind?.message}>
          {(c) => (
            <Select
              {...c}
              disabled={channel !== undefined}
              {...register("kind")}
            >
              {channelKindSchema.options.map((k) => (
                <option
                  key={k}
                  value={k}
                  disabled={k === "email" && !emailEnabled}
                >
                  {KIND_LABELS[k]}
                  {k === "email" && !emailEnabled
                    ? " (SMTP non configuré)"
                    : ""}
                </option>
              ))}
            </Select>
          )}
        </Field>
        <Field label="Nom" error={errors.name?.message}>
          {(c) => <Input {...c} {...register("name")} />}
        </Field>
        {(kind === "gotify" || kind === "webhook") && (
          <div className="sm:col-span-2">
            <Field
              label={
                kind === "gotify" ? "URL du serveur Gotify" : "URL du webhook"
              }
              error={errors.url?.message}
            >
              {(c) => (
                <Input
                  {...c}
                  type="url"
                  inputMode="url"
                  spellCheck={false}
                  className="font-mono"
                  placeholder="https://"
                  {...register("url")}
                />
              )}
            </Field>
          </div>
        )}
        {kind === "telegram" && (
          <Field
            label="Identifiant de la conversation"
            error={errors.chat_id?.message}
          >
            {(c) => (
              <Input
                {...c}
                spellCheck={false}
                className="font-mono"
                placeholder="-1001234567890"
                {...register("chat_id")}
              />
            )}
          </Field>
        )}
        {kind === "email" && (
          <div className="sm:col-span-2">
            <Field
              label="Destinataires (séparés par des virgules)"
              error={errors.recipients?.message}
            >
              {(c) => (
                <Input {...c} spellCheck={false} {...register("recipients")} />
              )}
            </Field>
          </div>
        )}
        {secretLabel && (
          <div className="sm:col-span-2">
            <Field
              label={
                channel?.has_secret
                  ? `${secretLabel} (laisser vide pour conserver)`
                  : secretLabel
              }
              error={errors.secret?.message}
            >
              {(c) => (
                <Input
                  {...c}
                  type="password"
                  autoComplete="off"
                  spellCheck={false}
                  className="font-mono"
                  {...register("secret")}
                />
              )}
            </Field>
          </div>
        )}
      </div>
      <fieldset className="space-y-1">
        <legend className="text-sm font-medium">Événements</legend>
        {eventSchema.options.map((e) => (
          <label key={e} className="flex items-center gap-2 text-sm">
            <Checkbox value={e} {...register("events")} />
            {EVENT_LABELS[e]}
          </label>
        ))}
        {errors.events?.message && (
          <p className="text-sm text-fault">{errors.events.message}</p>
        )}
      </fieldset>
      <label className="flex items-center gap-2 text-sm">
        <Checkbox {...register("enabled")} />
        Canal actif
      </label>
      {kind === "webhook" && (
        <p className="text-sm text-muted">
          Chaque requête porte l'en-tête{" "}
          <span className="font-mono">X-DeployOps-Signature: sha256=…</span>,
          HMAC-SHA256 du secret sur{" "}
          <span className="font-mono">horodatage + "." + corps</span>{" "}
          (horodatage dans{" "}
          <span className="font-mono">X-DeployOps-Timestamp</span>).
        </p>
      )}
      <div className="flex gap-2">
        <Button type="submit" size="sm" disabled={isSubmitting}>
          {isSubmitting ? "Enregistrement…" : "Enregistrer"}
        </Button>
        <Button type="button" size="sm" variant="ghost" onClick={onDone}>
          Annuler
        </Button>
      </div>
    </form>
  );
}
