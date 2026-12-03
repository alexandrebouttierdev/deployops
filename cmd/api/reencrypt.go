package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"deployops/internal/config"
	"deployops/internal/repository/postgres"
	"deployops/internal/usecase/rotation"
	"deployops/internal/wiring"
)

// runReencrypt re-encrypts every secret with the current key after a
// rotation (ADR-005). It is idempotent.
func runReencrypt(stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	keys, err := wiring.Keyring(cfg)
	if err != nil {
		return err
	}
	pool, err := postgres.NewPool(ctx, postgres.Options{URL: cfg.Database.URL.Reveal(), MaxConns: 2})
	if err != nil {
		return err
	}
	defer pool.Close()

	rep, err := rotation.Reencrypt(ctx, postgres.NewSecrets(pool), keys)
	fmt.Fprintf(stdout, "Clé courante : %s\nValeurs chiffrées : %d, rechiffrées : %d, modifiées entre-temps : %d, en échec : %d\n",
		keys.CurrentKeyID(), rep.Total, rep.Reencrypted, rep.Skipped, rep.Failed)
	if err != nil {
		return fmt.Errorf("rechiffrement incomplet, conservez les anciennes clés et relancez la commande : %w", err)
	}
	if len(cfg.Encryption.PreviousKeys) > 0 {
		fmt.Fprintln(stdout, "Terminé : DEPLOYOPS_ENCRYPTION_PREVIOUS_KEYS peut être vidée, puis l'API et le Worker redémarrés.")
	}
	return nil
}

// runVerifySecrets checks that the configured keys decrypt every stored
// secret, without writing (after a restore, ADR-014).
func runVerifySecrets(stdout io.Writer) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.FromEnv()
	if err != nil {
		return err
	}
	keys, err := wiring.Keyring(cfg)
	if err != nil {
		return err
	}
	pool, err := postgres.NewPool(ctx, postgres.Options{URL: cfg.Database.URL.Reveal(), MaxConns: 2})
	if err != nil {
		return err
	}
	defer pool.Close()

	rep, err := rotation.Verify(ctx, postgres.NewSecrets(pool), keys)
	fmt.Fprintf(stdout, "Clé courante : %s\nValeurs chiffrées : %d, illisibles : %d\n", keys.CurrentKeyID(), rep.Total, rep.Failed)
	if err != nil {
		return fmt.Errorf("des secrets ne sont pas lisibles avec la clé configurée (mauvaise clé ou ancienne clé manquante) : %w", err)
	}
	return nil
}
