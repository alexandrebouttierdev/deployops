import { startFakes } from "./fakes";

// Les faux services vivent pendant toute la session de tests.
export default async function globalSetup(): Promise<() => Promise<void>> {
  return startFakes();
}
