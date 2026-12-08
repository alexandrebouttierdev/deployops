import { useRef, useState } from "react";

/** Copies from a read-only input or selects its contents for manual copying. */
export function useCopyText(value: string) {
  const inputRef = useRef<HTMLInputElement>(null);
  const [result, setResult] = useState<{ value: string; status: "copied" | "selected" }>();
  const status = result?.value === value ? result.status : undefined;
  // Browsers omit Clipboard on insecure origins, even though DOM types require it.
  const { clipboard } = navigator as { clipboard?: Clipboard };
  const canCopy = typeof clipboard?.writeText === "function";

  async function copyOrSelect() {
    try {
      if (canCopy) {
        await clipboard.writeText(value);
        setResult({ value, status: "copied" });
        return;
      }
    } catch {
      // Copy can be refused even when the clipboard API is present.
    }
    const input = inputRef.current;
    if (input?.value !== value) return;
    input.focus();
    input.select();
    setResult({ value, status: "selected" });
  }

  return { inputRef, status, canCopy, copyOrSelect };
}
