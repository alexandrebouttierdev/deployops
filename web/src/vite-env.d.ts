/// <reference types="vite/client" />

/** Application version, injected at build time from package.json. */
declare const __APP_VERSION__: string;

interface ImportMetaEnv {
  readonly VITE_API_BASE_URL?: string;
}
