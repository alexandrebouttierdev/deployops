import { Check, Copy } from "lucide-react";
import { Button } from "@/components/ui/button";
import { Field } from "@/components/ui/field";
import { Input } from "@/components/ui/input";
import { formatDateTime } from "@/lib/format";
import { useCopyText } from "@/lib/use-copy-text";
import type { PasswordLink } from "./api";

/**
 * Shows a password link once: the server keeps only its hash, so it cannot
 * be displayed again.
 */
export function LinkNotice({ link, onClose }: { link: PasswordLink; onClose: () => void }) {
  const { inputRef, status, canCopy, copyOrSelect } = useCopyText(link.url);
  const copied = status === "copied";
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
            ref={inputRef}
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
          onClick={() => void copyOrSelect()}
        >
          {copied ? <Check aria-hidden="true" /> : <Copy aria-hidden="true" />}
          {copied ? "Copié" : canCopy ? "Copier le lien" : "Sélectionner le lien"}
        </Button>
        <Button size="sm" variant="ghost" onClick={onClose}>
          Fermer
        </Button>
      </div>
      {status === "selected" && <p className="text-sm">Copiez la sélection avec votre navigateur.</p>}
    </div>
  );
}
