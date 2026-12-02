import { useQueryClient } from "@tanstack/react-query";
import { Navigate, useNavigate, useSearchParams } from "react-router";
import { Wordmark } from "@/components/layout/Wordmark";
import { PipelineTrack } from "@/components/pipeline/PipelineTrack";
import { LoginForm } from "@/features/auth/LoginForm";
import { safeNextPath, setSignedIn, useCurrentUser } from "@/features/auth/session";

export function LoginPage() {
  const navigate = useNavigate();
  const queryClient = useQueryClient();
  const [params] = useSearchParams();
  const next = safeNextPath(params.get("next"));
  const { data: user } = useCurrentUser();
  if (user) return <Navigate to={next} replace />;

  return (
    <div className="grid min-h-dvh lg:grid-cols-[minmax(22rem,30rem)_1fr]">
      <aside className="flex flex-col bg-ink px-8 py-8 text-ink-text lg:px-12 lg:py-12">
        <Wordmark />
        <div className="hidden flex-1 flex-col justify-center lg:flex">
          <p className="mb-8 max-w-[28ch] text-xl leading-snug font-medium">
            Du commit au conteneur, chaque étape est vérifiée sur votre serveur.
          </p>
          <PipelineTrack orientation="vertical" animated />
        </div>
      </aside>

      <main className="flex items-center px-6 py-12 sm:px-12">
        <div className="w-full max-w-sm">
          <h1 className="text-2xl font-semibold tracking-tight">Connexion à DeployOps</h1>
          <p className="mt-2 mb-8 text-muted">Accédez à la console d'administration de cette instance.</p>
          <LoginForm
            onSuccess={(signedIn) => {
              setSignedIn(queryClient, signedIn);
              void navigate(next, { replace: true });
            }}
          />
        </div>
      </main>
    </div>
  );
}
