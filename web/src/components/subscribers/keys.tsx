import { useState } from "react";
import { Eye, EyeOff } from "lucide-react";
import { cn } from "@/lib/utils";
import { Field, Input, Segmented } from "@/components/ui";

/** SecretInput is a masked input for key material; it never prefills. */
export function SecretInput({
  value,
  onChange,
  placeholder,
  maxLength = 32,
  allowed = /[^0-9a-fA-F]/g,
  upper = true,
  autoFocus,
}: {
  value: string;
  onChange: (v: string) => void;
  placeholder?: string;
  maxLength?: number;
  /** Characters to strip as the user types. */
  allowed?: RegExp;
  upper?: boolean;
  autoFocus?: boolean;
}) {
  const [show, setShow] = useState(false);
  return (
    <div className="relative">
      <Input
        className={cn("mono pr-9", upper && "uppercase")}
        type={show ? "text" : "password"}
        autoComplete="off"
        spellCheck={false}
        autoFocus={autoFocus}
        maxLength={maxLength}
        placeholder={placeholder ?? "32 hex digits"}
        value={value}
        onChange={(e) => onChange(e.target.value.replace(allowed, ""))}
      />
      <button
        type="button"
        className="absolute top-1/2 right-2 -translate-y-1/2 text-fg-subtle hover:text-fg"
        onClick={() => setShow(!show)}
        title={show ? "Hide" : "Show"}
      >
        {show ? <EyeOff className="size-4" /> : <Eye className="size-4" />}
      </button>
    </div>
  );
}

export type KeyForm = {
  ki: string;
  opMode: "opc" | "op";
  secret: string;
  amf: string;
};
export const emptyKeys: KeyForm = {
  ki: "",
  opMode: "opc",
  secret: "",
  amf: "8000",
};
const hex32 = /^[0-9a-fA-F]{32}$/;

export function KeyFields({
  k,
  set,
}: {
  k: KeyForm;
  set: (k: KeyForm) => void;
}) {
  return (
    <div className="grid gap-4">
      <Field
        label="K (Ki)"
        error={
          k.ki && !hex32.test(k.ki) ? `${k.ki.length}/32 hex digits` : undefined
        }
      >
        <SecretInput value={k.ki} onChange={(ki) => set({ ...k, ki })} />
      </Field>
      <div className="space-y-1.5">
        <Segmented
          value={k.opMode}
          onChange={(opMode) => set({ ...k, opMode })}
          options={[
            { value: "opc", label: "OPc" },
            { value: "op", label: "OP" },
          ]}
        />
        <Field
          label={
            k.opMode === "opc" ? "OPc" : "OP (OPc is derived from K and OP)"
          }
          error={
            k.secret && !hex32.test(k.secret)
              ? `${k.secret.length}/32 hex digits`
              : undefined
          }
        >
          <SecretInput
            value={k.secret}
            onChange={(secret) => set({ ...k, secret })}
          />
        </Field>
      </div>
      <Field
        label="AMF"
        hint="Authentication management field; 8000 for most SIMs."
      >
        <Input
          className="mono w-32 uppercase"
          maxLength={4}
          value={k.amf}
          onChange={(e) =>
            set({ ...k, amf: e.target.value.replace(/[^0-9a-fA-F]/g, "") })
          }
        />
      </Field>
    </div>
  );
}

export const keysValid = (k: KeyForm) =>
  hex32.test(k.ki) && hex32.test(k.secret) && /^[0-9a-fA-F]{4}$/.test(k.amf);

export const keysBody = (k: KeyForm) => ({
  ki: k.ki,
  amf: k.amf,
  ...(k.opMode === "opc" ? { opc: k.secret } : { op: k.secret }),
});
