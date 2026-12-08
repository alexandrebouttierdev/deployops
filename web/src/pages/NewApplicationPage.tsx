import { zodResolver } from "@hookform/resolvers/zod";
import { useEffect, useMemo, useState } from "react";
import { useForm, useWatch } from "react-hook-form";
import { Link, useNavigate } from "react-router";
import { z } from "zod";
import { PageHeader } from "@/components/layout/PageHeader";
import { Panel } from "@/components/layout/Panel";
import { Alert } from "@/components/ui/alert";
import { Button, buttonVariants } from "@/components/ui/button";
import { Checkbox } from "@/components/ui/checkbox";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { Select } from "@/components/ui/select";
import {
  ENVIRONMENT_LABELS,
  environmentSchema,
  useCreateApplication,
  type EnvironmentName,
} from "@/features/applications/api";
import { PROVIDER_LABELS, useBranches, useGitConnections, useRepositories } from "@/features/git/api";
import { applyServerErrors } from "@/lib/api/form-errors";

const envSchema = z.object({ enabled: z.boolean(), branch: z.string(), auto_deploy: z.boolean() });

const schema = z
  .object({
    name: z.string().trim().min(1, "Donnez un nom à l'application.").max(100, "100 caractères au plus."),
    slug: z
      .string()
      .trim()
      .refine((v) => v === "" || (/^[a-z][a-z0-9-]{1,38}[a-z0-9]$/.test(v) && !v.includes("--")), {
        error: "3 à 40 caractères : minuscules, chiffres et tirets, commençant par une lettre.",
      }),
    description: z.string().trim().max(500, "500 caractères au plus."),
    git_connection_id: z.string().min(1, "Choisissez une connexion Git."),
    repository_external_id: z.string().min(1, "Choisissez un dépôt."),
    container_port: z.coerce.number<string>().int("Nombre entier attendu.").min(1, "Port entre 1 et 65535.").max(65535, "Port entre 1 et 65535."),
    build_context: z.string().trim(),
    dockerfile_path: z.string().trim(),
    health_check_path: z
      .string()
      .trim()
      .refine((v) => v === "" || (v.startsWith("/") && !v.startsWith("//")), "Chemin commençant par /, par exemple /health."),
    environments: z.object({ development: envSchema, staging: envSchema, production: envSchema }),
  })
  .superRefine((v, ctx) => {
    const enabled = environmentSchema.options.filter((e) => v.environments[e].enabled);
    if (enabled.length === 0) {
      ctx.addIssue({ code: "custom", path: ["environments"], message: "Activez au moins un environnement." });
    }
    for (const e of enabled) {
      if (!v.environments[e].branch) {
        ctx.addIssue({ code: "custom", path: ["environments", e, "branch"], message: "Choisissez une branche." });
      }
    }
  });
type Input = z.input<typeof schema>;
type Output = z.output<typeof schema>;

const noEnv = { enabled: false, branch: "", auto_deploy: false };

export function NewApplicationPage() {
  const navigate = useNavigate();
  const create = useCreateApplication();
  const [formError, setFormError] = useState<string | null>(null);
  const connections = useGitConnections();

  const {
    register,
    handleSubmit,
    control,
    getValues,
    setValue,
    setError,
    formState: { errors },
  } = useForm<Input, unknown, Output>({
    resolver: zodResolver(schema),
    defaultValues: {
      name: "",
      slug: "",
      description: "",
      git_connection_id: "",
      repository_external_id: "",
      container_port: "8080",
      build_context: ".",
      dockerfile_path: "Dockerfile",
      health_check_path: "",
      environments: { development: noEnv, staging: noEnv, production: { ...noEnv, enabled: true } },
    },
  });

  const connectionId = useWatch({ control, name: "git_connection_id" });
  const repoId = useWatch({ control, name: "repository_external_id" });
  const envValues = useWatch({ control, name: "environments" });
  const repositories = useRepositories(connectionId || undefined);
  const repos = useMemo(() => repositories.data?.pages.flatMap((p) => p.items) ?? [], [repositories.data]);
  const branches = useBranches(connectionId || undefined, repoId || undefined);
  const branchOptions = branches.data?.pages.flatMap((page) => page.items) ?? [];
  const defaultBranch = repos.find((repo) => repo.external_id === repoId)?.default_branch;
  const hasDefaultBranch = branchOptions.some((branch) => branch.name === defaultBranch);

  // Preselect the default branch once the branch options are rendered, so
  // that the selects show it.
  useEffect(() => {
    if (!defaultBranch || !hasDefaultBranch) return;
    for (const env of environmentSchema.options) {
      const field = `environments.${env}.branch` as const;
      if (!getValues(field)) setValue(field, defaultBranch);
    }
  }, [connectionId, repoId, defaultBranch, hasDefaultBranch, getValues, setValue]);

  function clearBranches() {
    for (const env of environmentSchema.options) setValue(`environments.${env}.branch`, "");
  }

  const active = (connections.data ?? []).filter((c) => c.status === "active");

  const submit = handleSubmit(async (v) => {
    setFormError(null);
    const envs = environmentSchema.options
      .filter((e) => v.environments[e].enabled)
      .map((e) => ({ environment: e, branch: v.environments[e].branch, auto_deploy: v.environments[e].auto_deploy }));
    try {
      const app = await create.mutateAsync({
        name: v.name,
        ...(v.slug ? { slug: v.slug } : {}),
        description: v.description,
        git_connection_id: v.git_connection_id,
        repository_external_id: v.repository_external_id,
        container_port: v.container_port,
        build_context: v.build_context,
        dockerfile_path: v.dockerfile_path,
        health_check_path: v.health_check_path,
        environments: envs,
      });
      void navigate(`/applications/${app.id}`);
    } catch (error) {
      const fields: Record<string, keyof Input | `environments.${EnvironmentName}.branch`> = {
        name: "name",
        slug: "slug",
        description: "description",
        git_connection_id: "git_connection_id",
        repository_external_id: "repository_external_id",
        container_port: "container_port",
        build_context: "build_context",
        dockerfile_path: "dockerfile_path",
        health_check_path: "health_check_path",
      };
      envs.forEach((e, i) => (fields[`environments[${i}].branch`] = `environments.${e.environment}.branch`));
      setFormError(applyServerErrors(error, setError, fields));
    }
  });

  if (connections.isSuccess && active.length === 0) {
    return (
      <>
        <PageHeader title="Nouvelle application" />
        <Alert tone="warn">
          Aucune connexion Git active. <Link to="/git" className="underline">Connectez un compte GitHub ou GitLab</Link>{" "}
          avant de créer une application.
        </Alert>
      </>
    );
  }

  return (
    <>
      <PageHeader
        title="Nouvelle application"
        description="DeployOps vérifie le dépôt et les branches auprès du fournisseur, puis prépare un projet Compose par environnement."
      />
      <form noValidate onSubmit={(e) => void submit(e)} className="space-y-6">
        {formError && <Alert>{formError}</Alert>}

        <Panel title="Identité">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Nom" error={errors.name?.message}>
              {(c) => <Input {...c} {...register("name")} />}
            </Field>
            <Field label="Identifiant (slug)" error={errors.slug?.message} hint="Facultatif et définitif : dérivé du nom s'il est vide.">
              {(c) => <Input {...c} className="font-mono" placeholder="mon-api" {...register("slug")} />}
            </Field>
          </div>
          <div className="mt-4">
            <Field label="Description" error={errors.description?.message}>
              {(c) => <Input {...c} {...register("description")} />}
            </Field>
          </div>
        </Panel>

        <Panel title="Source">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Connexion Git" error={errors.git_connection_id?.message}>
              {(c) => (
                <Select
                  {...c}
                  {...register("git_connection_id", {
                    onChange: () => {
                      setValue("repository_external_id", "");
                      clearBranches();
                    },
                  })}
                >
                  <option value="">Choisir…</option>
                  {active.map((conn) => (
                    <option key={conn.id} value={conn.id}>
                      {conn.name} ({PROVIDER_LABELS[conn.provider]} · {conn.account_login})
                    </option>
                  ))}
                </Select>
              )}
            </Field>
            <Field
              label="Dépôt"
              error={errors.repository_external_id?.message}
              hint={repositories.isFetching ? "Chargement des dépôts…" : undefined}
            >
              {(c) => (
                <Select {...c} disabled={!connectionId} {...register("repository_external_id", { onChange: clearBranches })}>
                  <option value="">{connectionId ? "Choisir…" : "Choisissez d'abord une connexion"}</option>
                  {repos.map((r) => (
                    <option key={r.external_id} value={r.external_id}>
                      {r.full_name}
                      {r.private ? " (privé)" : ""}
                    </option>
                  ))}
                </Select>
              )}
            </Field>
          </div>
          {repositories.hasNextPage && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              className="mt-2"
              disabled={repositories.isFetchingNextPage}
              onClick={() => void repositories.fetchNextPage()}
            >
              Charger plus de dépôts
            </Button>
          )}
          {repositories.isError && <p className="mt-2 text-sm text-fault">{repositories.error.message}</p>}
        </Panel>

        <Panel title="Environnements">
          {errors.environments?.message && <p className="mb-3 text-sm text-fault">{errors.environments.message}</p>}
          <ul className="divide-y divide-line">
            {environmentSchema.options.map((env) => {
              const enabled = envValues[env].enabled;
              const branchError = errors.environments?.[env]?.branch?.message;
              return (
                <li key={env} className="grid items-center gap-3 py-3 sm:grid-cols-[12rem_1fr_auto]">
                  <label className="flex items-center gap-2 font-medium">
                    <Checkbox {...register(`environments.${env}.enabled`)} />
                    {ENVIRONMENT_LABELS[env]}
                  </label>
                  <Field label={`Branche ${ENVIRONMENT_LABELS[env]}`} error={branchError}>
                    {(c) => (
                      <Select {...c} disabled={!enabled || !branches.data} {...register(`environments.${env}.branch`)}>
                        <option value="">{repoId ? "Choisir…" : "Choisissez d'abord un dépôt"}</option>
                        {branchOptions.map((b) => (
                          <option key={b.name} value={b.name}>
                            {b.name}
                          </option>
                        ))}
                      </Select>
                    )}
                  </Field>
                  <label className="flex items-center gap-2 text-sm">
                    <Checkbox disabled={!enabled} {...register(`environments.${env}.auto_deploy`)} />
                    Déployer à chaque push
                  </label>
                </li>
              );
            })}
          </ul>
          {branches.hasNextPage && (
            <Button
              type="button"
              variant="ghost"
              size="sm"
              disabled={branches.isFetching}
              onClick={() => void branches.fetchNextPage()}
            >
              Charger plus de branches
            </Button>
          )}
          {branches.isError && <p role="alert" className="mt-2 text-sm text-fault">{branches.error.message}</p>}
        </Panel>

        <Panel title="Build et exécution">
          <div className="grid gap-4 sm:grid-cols-2">
            <Field label="Contexte de build" error={errors.build_context?.message} hint="Répertoire du dépôt, relatif à la racine.">
              {(c) => <Input {...c} className="font-mono" {...register("build_context")} />}
            </Field>
            <Field label="Dockerfile" error={errors.dockerfile_path?.message} hint="Relatif au contexte de build.">
              {(c) => <Input {...c} className="font-mono" {...register("dockerfile_path")} />}
            </Field>
            <Field label="Port du conteneur" error={errors.container_port?.message} hint="Port HTTP écouté par l'application.">
              {(c) => <Input {...c} inputMode="numeric" {...register("container_port")} />}
            </Field>
            <Field label="Chemin de vérification de santé" error={errors.health_check_path?.message} hint="Facultatif, par exemple /health.">
              {(c) => <Input {...c} className="font-mono" placeholder="/health" {...register("health_check_path")} />}
            </Field>
          </div>
        </Panel>

        <div className="flex gap-2">
          <Button type="submit" disabled={create.isPending}>
            {create.isPending ? "Création…" : "Créer l'application"}
          </Button>
          <Link to="/applications" className={buttonVariants({ variant: "ghost" })}>
            Annuler
          </Link>
        </div>
      </form>
    </>
  );
}
