import { zodResolver } from "@hookform/resolvers/zod";
import { useMutation } from "@tanstack/react-query";
import { useId } from "react";
import { useForm } from "react-hook-form";
import { Button } from "@/components/ui/button";
import { Input } from "@/components/ui/input";
import { Label } from "@/components/ui/label";
import { login } from "./api";
import { loginErrorMessage } from "./errors";
import { loginSchema, type CurrentUser, type LoginInput } from "./schemas";

interface LoginFormProps {
  onSuccess: (user: CurrentUser) => void;
}

export function LoginForm({ onSuccess }: LoginFormProps) {
  const ids = { email: useId(), password: useId(), emailError: useId(), passwordError: useId() };
  const {
    register,
    handleSubmit,
    formState: { errors },
  } = useForm<LoginInput>({ resolver: zodResolver(loginSchema), defaultValues: { email: "", password: "" } });

  const mutation = useMutation({ mutationFn: login, onSuccess, meta: { signIn: true } });

  return (
    <form noValidate onSubmit={(event) => {
        void handleSubmit((values) => {
          mutation.mutate(values);
        })(event);
      }} className="space-y-5">
      {mutation.isError && (
        <p role="alert" className="rounded-control border border-fault/30 bg-fault-tint px-3 py-2.5 text-sm text-fault">
          {loginErrorMessage(mutation.error)}
        </p>
      )}

      <div className="space-y-1.5">
        <Label htmlFor={ids.email}>Adresse e-mail</Label>
        <Input
          id={ids.email}
          type="email"
          autoComplete="username"
          autoFocus
          aria-invalid={errors.email ? true : undefined}
          aria-describedby={errors.email ? ids.emailError : undefined}
          {...register("email")}
        />
        {errors.email && (
          <p id={ids.emailError} className="text-sm text-fault">
            {errors.email.message}
          </p>
        )}
      </div>

      <div className="space-y-1.5">
        <Label htmlFor={ids.password}>Mot de passe</Label>
        <Input
          id={ids.password}
          type="password"
          autoComplete="current-password"
          aria-invalid={errors.password ? true : undefined}
          aria-describedby={errors.password ? ids.passwordError : undefined}
          {...register("password")}
        />
        {errors.password && (
          <p id={ids.passwordError} className="text-sm text-fault">
            {errors.password.message}
          </p>
        )}
      </div>

      <Button type="submit" className="w-full" disabled={mutation.isPending}>
        {mutation.isPending ? "Connexion…" : "Se connecter"}
      </Button>
    </form>
  );
}
