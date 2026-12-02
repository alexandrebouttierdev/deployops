import type { FieldValues, Path, UseFormSetError } from "react-hook-form";
import { ApiError, NETWORK_ERROR } from "./client";

/**
 * Shows server validation details on the matching form fields. Returns the
 * message to display globally (for errors not tied to a known field).
 */
export function applyServerErrors<T extends FieldValues>(
  error: unknown,
  setError: UseFormSetError<T>,
  fields: Partial<Record<string, Path<T>>>,
): string | null {
  if (!(error instanceof ApiError)) return "L'opération a échoué. Réessayez.";
  if (error.code === NETWORK_ERROR) return "Le serveur DeployOps ne répond pas. Réessayez dans un instant.";
  let unmatched = false;
  for (const detail of error.details) {
    const field = detail.field ? fields[detail.field] : undefined;
    if (field) setError(field, { type: "server", message: detail.message });
    else unmatched = true;
  }
  if (error.details.length === 0 || unmatched) {
    const extra = error.details.filter((d) => !d.field || !fields[d.field]).map((d) => d.message);
    return [error.message, ...extra].join(" ");
  }
  return null;
}

/** A short, human message for any failed request. */
export function errorMessage(error: unknown): string {
  if (error instanceof ApiError) {
    if (error.code === NETWORK_ERROR) return "Le serveur DeployOps ne répond pas.";
    return [error.message, ...error.details.map((d) => d.message)].join(" ");
  }
  return "L'opération a échoué.";
}
