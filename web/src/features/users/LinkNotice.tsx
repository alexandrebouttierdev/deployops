import { Check, Copy } from "lucide-react";
import { useState } from "react";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { formatDateTime } from "@/lib/format";
import type { PasswordLink } from "./api";

/**
 * Shows a password link once: the server keeps only its hash, so it cannot
 * be displayed again.
 */
export function LinkNotice({ link, onClose }: { link: PasswordLink; onClose: () => void }) {
  const [copied, setCopied] = useState(false);
  const what = link.purpose === "activation" ? "Lien d'activation" : "Lien de réinitialisation";

  return (
    <div role="status" className="space-y-3 rounded-control border border-petrol/30 bg-petrol-tint p-4">
      <p className="font-medium">
        {what} pour {link.user.email}
      </p>
      <Field
        label={what}
        hint={`Transmettez-le à cette personne par un canal sûr. Valable jusqu'au ${formatDateTime(link.expires_at)}, une seule fois. Il ne sera plus affiché.`}
      >
        {(c) => (
          <Input
            {...c}
            readOnly
            value={link.url}
            className="font-mono text-sm"
            onFocus={(e) => {
              e.currentTarget.select();
            }}
          />
        )}
      </Field>
      <div className="flex flex-wrap gap-2">
        <Button
          size="sm"
          onClick={() => {
            void navigator.clipboard.writeText(link.url).then(
              () => {
                setCopied(true);
              },
              () => {
                setCopied(false);
              },
            );
          }}
        >
          {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
          {copied ? "Copié" : "Copier le lien"}
        </Button>
        <Button size="sm" variant="ghost" onClick={onClose}>
          Fermer
        </Button>
      </div>
    </div>
  );
}
