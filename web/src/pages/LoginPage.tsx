import { useNavigate } from "react-router";
import { Wordmark } from "@/components/layout/Wordmark";
import { PipelineTrack } from "@/components/pipeline/PipelineTrack";
import { LoginForm } from "@/features/auth/LoginForm";

export function LoginPage() {
  const navigate = useNavigate();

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
          <LoginForm onSuccess={() => void navigate("/")} />
        </div>
      </main>
    </div>
  );
}
