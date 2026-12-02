import { Badge, type BadgeTone } from "@/components/ui/badge";
import { STATUS_LABELS, type DeploymentStatus } from "./api";

const TONES: Record<DeploymentStatus, BadgeTone> = {
  queued: "neutral",
  preparing: "warn",
  building: "warn",
  scanning: "warn",
  deploying: "warn",
  verifying: "warn",
  blocked: "fault",
  failed: "fault",
  cancelled: "neutral",
  succeeded: "ok",
};

export function DeploymentStatusBadge({ status }: { status: DeploymentStatus }) {
  return <Badge tone={TONES[status]}>{STATUS_LABELS[status]}</Badge>;
}
